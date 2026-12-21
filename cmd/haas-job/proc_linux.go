package main

import (
	"bytes"
	"os"
	"strconv"
	"syscall"
)

// process identifies a process across PID reuse.
type process struct {
	pid   int
	start string // start time in clock ticks since boot
}

// stat reads the parent and start time of a process.
func stat(pid int) (ppid int, start string, ok bool) {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return 0, "", false
	}
	// The command name is in parentheses and may contain any character.
	fields := bytes.Fields(b[bytes.LastIndexByte(b, ')')+1:])
	if len(fields) < 20 {
		return 0, "", false
	}
	ppid, err = strconv.Atoi(string(fields[1]))
	return ppid, string(fields[19]), err == nil
}

// descendants lists every process below this one. Because this process is a
// child subreaper, that includes processes that daemonized or called setsid.
func descendants() []process {
	dir, err := os.Open("/proc")
	if err != nil {
		return nil
	}
	defer func() { _ = dir.Close() }()
	names, _ := dir.Readdirnames(-1)
	children := make(map[int][]process)
	for _, name := range names {
		pid, err := strconv.Atoi(name)
		if err != nil {
			continue
		}
		if ppid, start, ok := stat(pid); ok {
			children[ppid] = append(children[ppid], process{pid, start})
		}
	}
	var found []process
	seen := map[int]bool{os.Getpid(): true}
	for queue := []int{os.Getpid()}; len(queue) > 0; queue = queue[1:] {
		for _, p := range children[queue[0]] {
			if !seen[p.pid] {
				seen[p.pid] = true
				found = append(found, p)
				queue = append(queue, p.pid)
			}
		}
	}
	return found
}

// signal holds a pidfd (where the kernel has them) while it checks identity.
func (p process) signal(signals ...syscall.Signal) {
	handle, err := os.FindProcess(p.pid)
	if err != nil {
		return
	}
	defer func() { _ = handle.Release() }()
	if _, start, ok := stat(p.pid); !ok || start != p.start {
		return
	}
	for _, s := range signals {
		_ = handle.Signal(s)
	}
}

func terminateAll() {
	for _, p := range descendants() {
		p.signal(syscall.SIGTERM, syscall.SIGCONT)
	}
}

// killAll freezes the tree first so that it cannot fork faster than it is killed.
func killAll() {
	frozen := make(map[process]bool)
	for range 50 {
		before := len(frozen)
		for _, p := range descendants() {
			if !frozen[p] {
				frozen[p] = true
				p.signal(syscall.SIGSTOP)
			}
		}
		if len(frozen) == before {
			break
		}
	}
	for _, p := range descendants() {
		p.signal(syscall.SIGKILL)
	}
}
