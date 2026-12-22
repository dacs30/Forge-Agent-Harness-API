// Command haas-job supervises one background job inside a container. HaaS
// copies it into the container and starts it with a detached exec.
// See docs/jobs.md for the design and internal/adapters/docker/jobproto for the file format.
package main

import (
	"errors"
	"flag"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"haas/internal/adapters/docker/jobproto"
	"haas/internal/domain"
)

const (
	pollInterval = 200 * time.Millisecond
	drainTimeout = 2 * time.Second

	prSetChildSubreaper = 36
)

func main() {
	// The parent-death signal of the command follows this thread, not the process.
	runtime.LockOSThread()
	if len(os.Args) == 3 && os.Args[1] == "probe" {
		if supervised(os.Args[2]) {
			os.Exit(0)
		}
		os.Exit(1)
	}
	if len(os.Args) > 1 && (os.Args[1] == "status" || os.Args[1] == "logs") {
		runtime.GOMAXPROCS(1)
		os.Exit(read(os.Args[1:], os.Stdout))
	}
	if len(os.Args) > 1 && os.Args[1] == "cat" {
		os.Exit(cat(os.Args[2:], os.Stdout))
	}
	if len(os.Args) < 2 || os.Args[1] != "run" {
		os.Exit(2)
	}
	flags := flag.NewFlagSet("run", flag.ExitOnError)
	s := &supervisor{}
	flags.StringVar(&s.id, "id", "", "job ID")
	flags.StringVar(&s.dir, "dir", "", "working directory")
	flags.DurationVar(&s.timeout, "timeout", 0, "time limit")
	flags.DurationVar(&s.grace, "grace", 10*time.Second, "time between SIGTERM and SIGKILL")
	flags.Int64Var(&s.segmentSize, "segment", 512<<10, "log segment size")
	prune := flags.String("prune", "", "comma-separated jobs whose files to remove")
	_ = flags.Parse(os.Args[2:])
	if s.id == "" || flags.NArg() == 0 {
		os.Exit(2)
	}
	for id := range strings.SplitSeq(*prune, ",") {
		if id != "" && id != s.id {
			_ = os.RemoveAll(jobproto.Dir(id))
		}
	}
	os.Exit(s.run(flags.Args()))
}

// supervised reports whether a supervisor for the job is running.
func supervised(id string) bool {
	entries, _ := os.ReadDir("/proc")
	for _, e := range entries {
		if _, err := strconv.Atoi(e.Name()); err != nil {
			continue
		}
		b, _ := os.ReadFile("/proc/" + e.Name() + "/cmdline")
		if strings.HasPrefix(string(b), jobproto.Supervisor+"\x00run\x00-id="+id+"\x00") {
			return true
		}
	}
	return false
}

type supervisor struct {
	id, dir        string
	timeout, grace time.Duration
	segmentSize    int64

	stdout, stderr *segmentLog

	mu     sync.Mutex // guards status and its file
	status jobproto.Status
}

// save overwrites the status in place. It opens the path each time so that a
// workload deleting the file loses at most one update.
func (s *supervisor) save(update func(*jobproto.Status)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if update != nil {
		update(&s.status)
	}
	s.status.Stdout, s.status.Stderr = s.stdout.state(), s.stderr.state()
	b, err := s.status.Encode()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(jobproto.Dir(s.id), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(jobproto.StatusPath(s.id), os.O_WRONLY|os.O_CREATE, 0o644)
	if err != nil {
		return err
	}
	_, err = f.WriteAt(b, 0)
	return errors.Join(err, f.Close())
}

func (s *supervisor) run(command []string) int {
	reserveThreads()
	// Handle rather than ignore these: ignored signals are inherited by the job.
	stray := make(chan os.Signal, 1)
	signal.Notify(stray, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP, syscall.SIGQUIT, syscall.SIGUSR1, syscall.SIGUSR2)
	childExit := make(chan os.Signal, 1)
	signal.Notify(childExit, syscall.SIGCHLD)

	publish := func() { _ = s.save(nil) }
	s.stdout = &segmentLog{jobID: s.id, stream: "stdout", size: s.segmentSize, publish: publish}
	s.stderr = &segmentLog{jobID: s.id, stream: "stderr", size: s.segmentSize, publish: publish}
	// Never run a command whose outcome cannot be recorded.
	if err := s.save(func(st *jobproto.Status) {
		st.State, st.SegmentSize = domain.JobStarting, s.segmentSize
	}); err != nil {
		return jobproto.ExitNotRun
	}
	if s.cancelled() {
		return s.finish(func(st *jobproto.Status) { st.State = domain.JobCancelled })
	}
	pid, drained, err := s.start(command)
	if err != nil {
		return s.finish(func(st *jobproto.Status) { st.State, st.Reason = domain.JobFailed, failureReason(err) })
	}
	started := time.Now()
	_ = s.save(func(st *jobproto.Status) { st.State, st.StartedMS = domain.JobRunning, started.UnixMilli() })

	outcome, exit := s.supervise(pid, started, childExit)

	// No writers remain, so this ends at once unless a process outside the job
	// has somehow kept a pipe open.
	select {
	case <-drained:
	case <-time.After(drainTimeout):
	}
	return s.finish(func(st *jobproto.Status) {
		st.State = outcome
		code := exit.ExitStatus()
		if exit.Signaled() {
			st.Signal = int(exit.Signal())
			code = 128 + st.Signal
		}
		st.ExitCode = &code
	})
}

func (s *supervisor) finish(update func(*jobproto.Status)) int {
	err := s.save(func(st *jobproto.Status) {
		update(st)
		st.FinishedMS = time.Now().UnixMilli()
	})
	if err != nil {
		_ = s.save(nil)
	}
	return s.status.ProcessExitCode()
}

func (s *supervisor) cancelled() bool {
	_, err := os.Lstat(jobproto.CancelPath(s.id))
	return err == nil
}

// supervise returns once every process of the job is gone.
func (s *supervisor) supervise(pid int, started time.Time, childExit <-chan os.Signal) (outcome domain.JobState, exit syscall.WaitStatus) {
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()
	var exited bool
	var killAt time.Time
	stop := func(why domain.JobState) {
		outcome, killAt = why, time.Now().Add(s.grace)
		terminateAll()
	}
	var published [2]jobproto.Log
	for {
		// Check for exit first: a command that has already ended was not cancelled.
		for {
			var ws syscall.WaitStatus
			got, err := syscall.Wait4(-1, &ws, syscall.WNOHANG, nil)
			if err == syscall.EINTR {
				continue
			}
			if err != nil { // ECHILD: as a subreaper, this means no descendants
				if outcome == "" {
					outcome = domain.JobExited
				}
				return outcome, exit
			}
			if got == 0 {
				break
			}
			if got == pid {
				exited, exit = true, ws
			}
		}
		switch {
		case outcome != "":
			if time.Now().After(killAt) {
				killAll()
			}
		case exited:
			stop(domain.JobExited) // clean up what the command left behind
		case s.cancelled():
			stop(domain.JobCancelled)
		case s.timeout > 0 && time.Since(started) >= s.timeout:
			stop(domain.JobTimedOut)
		}
		if now := [2]jobproto.Log{s.stdout.state(), s.stderr.state()}; now != published {
			published = now
			_ = s.save(nil)
		}
		select {
		case <-childExit:
		case <-ticker.C:
		}
	}
}

type workingDirError struct{ error }

// start launches the command. The channel closes when both pipes reach EOF.
func (s *supervisor) start(command []string) (int, <-chan struct{}, error) {
	if _, _, errno := syscall.RawSyscall(syscall.SYS_PRCTL, prSetChildSubreaper, 1, 0); errno != 0 {
		return 0, nil, errno
	}
	if s.dir != "" {
		if err := os.Chdir(s.dir); err != nil {
			return 0, nil, workingDirError{err}
		}
	}
	path, err := exec.LookPath(command[0])
	if err != nil {
		return 0, nil, err
	}
	null, err := os.Open(os.DevNull)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = null.Close() }()

	var pipes [2][2]int
	for i := range pipes {
		if err := syscall.Pipe2(pipes[i][:], syscall.O_CLOEXEC); err != nil {
			return 0, nil, err
		}
		defer func() { _ = syscall.Close(pipes[i][1]) }()
	}
	pid, err := syscall.ForkExec(path, command, &syscall.ProcAttr{
		Env:   os.Environ(),
		Files: []uintptr{null.Fd(), uintptr(pipes[0][1]), uintptr(pipes[1][1])},
		Sys:   &syscall.SysProcAttr{Setsid: true, Pdeathsig: syscall.SIGKILL},
	})
	if err != nil {
		return 0, nil, err
	}
	var pumps sync.WaitGroup
	for i, log := range []*segmentLog{s.stdout, s.stderr} {
		// Only the read end is non-blocking: the job must see ordinary pipes.
		_ = syscall.SetNonblock(pipes[i][0], true)
		pipe := os.NewFile(uintptr(pipes[i][0]), "pipe")
		pumps.Go(func() {
			buf := make([]byte, 32<<10)
			for {
				n, err := pipe.Read(buf)
				log.Write(buf[:n])
				if err != nil {
					return
				}
			}
		})
	}
	drained := make(chan struct{})
	go func() { pumps.Wait(); close(drained) }()
	return pid, drained, nil
}

func failureReason(err error) string {
	var dir workingDirError
	switch {
	case errors.As(err, &dir):
		return jobproto.ReasonWorkingDir
	case errors.Is(err, exec.ErrNotFound), errors.Is(err, fs.ErrNotExist):
		return jobproto.ReasonNotFound
	case errors.Is(err, fs.ErrPermission), errors.Is(err, syscall.ENOEXEC), errors.Is(err, syscall.EISDIR):
		return jobproto.ReasonNotExecutable
	case errors.Is(err, syscall.EAGAIN), errors.Is(err, syscall.ENOMEM):
		return jobproto.ReasonResources
	}
	return jobproto.ReasonStart
}

// reserveThreads creates the threads the runtime will need up front. A job can
// use up the container's PID limit, and the Go runtime aborts if it cannot
// create a thread then. Idle threads are kept and reused.
func reserveThreads() {
	runtime.GOMAXPROCS(1)
	const n = 6
	var ready, done sync.WaitGroup
	release := make(chan struct{})
	ready.Add(n)
	for range n {
		done.Go(func() {
			runtime.LockOSThread()
			defer runtime.UnlockOSThread()
			ready.Done()
			<-release
		})
	}
	ready.Wait()
	close(release)
	done.Wait()
	// The first use runs a one-time pidfd support check that clones a process.
	if p, err := os.FindProcess(os.Getpid()); err == nil {
		_ = p.Release()
	}
}
