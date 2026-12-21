package engine

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strings"
	"time"

	"github.com/containerd/errdefs"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/image"
	"github.com/docker/docker/client"
	"github.com/docker/docker/pkg/stdcopy"
	"github.com/google/uuid"

	"haas/internal/config"
	"haas/internal/domain"
)

type DockerEngine struct {
	client *client.Client
	logger *slog.Logger
	config *config.Config
}

const defaultWorkspaceDir = "/workspace"

func NewDockerEngine(cfg *config.Config, logger *slog.Logger) (*DockerEngine, error) {
	opts := []client.Opt{client.FromEnv, client.WithAPIVersionNegotiation()}
	if cfg.DockerHost != "" {
		opts = append(opts, client.WithHost(cfg.DockerHost))
	}

	cli, err := client.NewClientWithOpts(opts...)
	if err != nil {
		return nil, fmt.Errorf("docker client: %w", err)
	}

	// Verify connectivity
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := cli.Ping(ctx); err != nil {
		return nil, fmt.Errorf("docker ping: %w", err)
	}

	if cfg.DeploymentID == "" {
		cfg.DeploymentID = uuid.NewString()
	}
	return &DockerEngine{
		client: cli,
		logger: logger,
		config: cfg,
	}, nil
}

func (e *DockerEngine) CreateContainer(ctx context.Context, env *domain.Environment) (string, error) {
	if !env.Spec.NetworkPolicy.Valid() {
		return "", fmt.Errorf("unsupported network policy %q", env.Spec.NetworkPolicy)
	}
	// Check if the image already exists locally (e.g. snapshot images are local-only).
	// Only pull from a registry when it is not found locally.
	_, _, localErr := e.client.ImageInspectWithRaw(ctx, env.Spec.Image)
	if localErr != nil {
		e.logger.Info("pulling image", "image", env.Spec.Image, "env_id", env.ID)
		pullResp, err := e.client.ImagePull(ctx, env.Spec.Image, image.PullOptions{})
		if err != nil {
			return "", fmt.Errorf("image pull: %w", err)
		}
		// Drain the pull response to complete the pull
		io.Copy(io.Discard, pullResp)
		pullResp.Close()
	} else {
		e.logger.Info("image found locally, skipping pull", "image", env.Spec.Image, "env_id", env.ID)
	}

	containerCfg := containerConfig(env, e.config.DeploymentID)

	hostCfg := securityHostConfig(env.Spec)
	hostCfg.NetworkMode = networkMode(env.Spec.NetworkPolicy)

	resp, err := e.client.ContainerCreate(ctx, containerCfg, hostCfg, nil, nil, "haas-"+env.ID)
	if err != nil {
		return "", fmt.Errorf("container create: %w", err)
	}

	e.logger.Info("container created", "container_id", resp.ID[:12], "env_id", env.ID)
	return resp.ID, nil
}

func containerConfig(env *domain.Environment, deploymentID string) *container.Config {
	envVars := make([]string, 0, len(env.Spec.EnvVars))
	for k, v := range env.Spec.EnvVars {
		envVars = append(envVars, k+"="+v)
	}

	return &container.Config{
		Image: env.Spec.Image,
		Env:   envVars,
		// Docker creates the working directory when the container starts if it
		// does not already exist in the image.
		WorkingDir: defaultWorkspaceDir,
		Labels: map[string]string{
			"haas.deployment.id":  deploymentID,
			"haas.environment.id": env.ID,
			"haas.managed":        "true",
		},
		// Keep container alive with a long-running process
		Cmd: []string{"sleep", "infinity"},
	}
}

func (e *DockerEngine) StartContainer(ctx context.Context, containerID string) error {
	if err := e.client.ContainerStart(ctx, containerID, container.StartOptions{}); err != nil {
		return fmt.Errorf("container start: %w", err)
	}
	return nil
}

type ContainerInfo struct {
	ID, EnvID, State string
	Owned            bool
}

// Snapshot images may pass labels on to unrelated containers. Require
// the exact generated name in addition to all three ownership labels.
func ownsContainer(labels map[string]string, name, owner string) bool {
	id := labels["haas.environment.id"]
	return strings.TrimSpace(owner) != "" && labels["haas.deployment.id"] == owner && labels["haas.managed"] == "true" && id != "" && name == "/haas-"+id
}

func (e *DockerEngine) Containers(ctx context.Context) ([]ContainerInfo, error) {
	list, err := e.client.ContainerList(ctx, container.ListOptions{All: true})
	if err != nil {
		return nil, err
	}
	result := make([]ContainerInfo, 0, len(list))
	for _, c := range list {
		owned := len(c.Names) > 0 && ownsContainer(c.Labels, c.Names[0], e.config.DeploymentID)
		result = append(result, ContainerInfo{ID: c.ID, EnvID: c.Labels["haas.environment.id"], State: c.State, Owned: owned})
	}
	return result, nil
}

func (e *DockerEngine) StopContainer(ctx context.Context, containerID string) error {
	info, err := e.client.ContainerInspect(ctx, containerID)
	if errdefs.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("inspect before removal: %w", err)
	}
	if info.ContainerJSONBase == nil || info.ID != containerID || info.Config == nil || !ownsContainer(info.Config.Labels, info.Name, e.config.DeploymentID) {
		return fmt.Errorf("refusing to remove unowned container %s", containerID)
	}
	timeout := 10
	stopOpts := container.StopOptions{Timeout: &timeout}
	if err := e.client.ContainerStop(ctx, containerID, stopOpts); err != nil {
		e.logger.Warn("container stop error (may already be stopped)", "error", err, "container_id", containerID)
	}

	if err := e.client.ContainerRemove(ctx, containerID, container.RemoveOptions{
		Force: true,
	}); err != nil {
		if errdefs.IsNotFound(err) {
			return nil
		}
		return fmt.Errorf("container remove: %w", err)
	}

	e.logger.Info("container removed", "container_id", containerID)
	return nil
}

// ExecResult holds the exec ID and the attached stream reader.
type ExecResult struct {
	ExecID string
	Reader io.ReadCloser
}

func (e *DockerEngine) Exec(ctx context.Context, containerID string, req domain.ExecRequest) (io.ReadCloser, error) {
	execCfg := container.ExecOptions{
		Cmd:          req.Command,
		AttachStdout: true,
		AttachStderr: true,
		Tty:          false,
	}
	if req.WorkingDir != "" {
		execCfg.WorkingDir = req.WorkingDir
	}

	execResp, err := e.client.ContainerExecCreate(ctx, containerID, execCfg)
	if err != nil {
		return nil, fmt.Errorf("exec create: %w", err)
	}

	attachResp, err := e.client.ContainerExecAttach(ctx, execResp.ID, container.ExecAttachOptions{})
	if err != nil {
		return nil, fmt.Errorf("exec attach: %w", err)
	}

	// Return a wrapper that exposes the exec ID for exit code retrieval
	return &execReadCloser{
		reader: attachResp.Reader,
		conn:   attachResp.Conn,
		execID: execResp.ID,
	}, nil
}

type execReadCloser struct {
	reader io.Reader
	conn   io.Closer
	execID string
}

func (e *execReadCloser) Read(p []byte) (int, error) {
	return e.reader.Read(p)
}

func (e *execReadCloser) Close() error {
	return e.conn.Close()
}

func (e *execReadCloser) ExecID() string {
	return e.execID
}

func (e *DockerEngine) ExecInteractive(ctx context.Context, containerID string, req domain.ExecRequest) (InteractiveSession, error) {
	execCfg := container.ExecOptions{
		Cmd:          req.Command,
		AttachStdin:  true,
		AttachStdout: true,
		AttachStderr: true,
		Tty:          true,
	}
	if req.WorkingDir != "" {
		execCfg.WorkingDir = req.WorkingDir
	}

	execResp, err := e.client.ContainerExecCreate(ctx, containerID, execCfg)
	if err != nil {
		return nil, fmt.Errorf("exec create: %w", err)
	}

	attachResp, err := e.client.ContainerExecAttach(ctx, execResp.ID, container.ExecAttachOptions{Tty: true})
	if err != nil {
		return nil, fmt.Errorf("exec attach: %w", err)
	}

	return &interactiveSession{
		conn:   attachResp.Conn,
		reader: attachResp.Reader,
		execID: execResp.ID,
		client: e.client,
	}, nil
}

type interactiveSession struct {
	conn   net.Conn
	reader *bufio.Reader
	execID string
	client *client.Client
}

func (s *interactiveSession) Write(p []byte) (int, error) {
	return s.conn.Write(p)
}

func (s *interactiveSession) Reader() io.Reader {
	return s.reader
}

func (s *interactiveSession) Resize(ctx context.Context, cols, rows uint) error {
	return s.client.ContainerExecResize(ctx, s.execID, container.ResizeOptions{
		Width:  cols,
		Height: rows,
	})
}

func (s *interactiveSession) Close() error {
	return s.conn.Close()
}

func (s *interactiveSession) ExecID() string {
	return s.execID
}

func (e *DockerEngine) ExecExitCode(ctx context.Context, execID string) (int, error) {
	inspect, err := e.client.ContainerExecInspect(ctx, execID)
	if err != nil {
		return -1, fmt.Errorf("exec inspect: %w", err)
	}
	return inspect.ExitCode, nil
}

func (e *DockerEngine) ListFiles(ctx context.Context, containerID string, path string) ([]domain.FileInfo, error) {
	if path == "" {
		path = "/"
	}

	execCfg := container.ExecOptions{
		Cmd:          []string{"find", path, "-maxdepth", "1", "-printf", `%f\t%s\t%T@\t%y\n`},
		AttachStdout: true,
		AttachStderr: true,
		Tty:          false,
	}

	execResp, err := e.client.ContainerExecCreate(ctx, containerID, execCfg)
	if err != nil {
		return nil, fmt.Errorf("exec create for ls: %w", err)
	}

	attachResp, err := e.client.ContainerExecAttach(ctx, execResp.ID, container.ExecAttachOptions{})
	if err != nil {
		return nil, fmt.Errorf("exec attach for ls: %w", err)
	}
	defer attachResp.Close()

	var stdout, stderr bytes.Buffer
	if _, err := stdcopy.StdCopy(&stdout, &stderr, attachResp.Reader); err != nil {
		return nil, fmt.Errorf("reading ls output: %w", err)
	}

	// Check for find command errors - fall back to ls if find not available
	if stderr.Len() > 0 && stdout.Len() == 0 {
		return e.listFilesWithLS(ctx, containerID, path)
	}

	return parseFileList(path, stdout.String()), nil
}

func (e *DockerEngine) listFilesWithLS(ctx context.Context, containerID string, path string) ([]domain.FileInfo, error) {
	execCfg := container.ExecOptions{
		Cmd:          []string{"ls", "-la", path},
		AttachStdout: true,
		AttachStderr: true,
		Tty:          false,
	}

	execResp, err := e.client.ContainerExecCreate(ctx, containerID, execCfg)
	if err != nil {
		return nil, fmt.Errorf("exec create for ls fallback: %w", err)
	}

	attachResp, err := e.client.ContainerExecAttach(ctx, execResp.ID, container.ExecAttachOptions{})
	if err != nil {
		return nil, fmt.Errorf("exec attach for ls fallback: %w", err)
	}
	defer attachResp.Close()

	var stdout, stderr bytes.Buffer
	if _, err := stdcopy.StdCopy(&stdout, &stderr, attachResp.Reader); err != nil {
		return nil, fmt.Errorf("reading ls fallback output: %w", err)
	}

	return parseLSOutput(path, stdout.String()), nil
}

func parseFileList(basePath, output string) []domain.FileInfo {
	var files []domain.FileInfo
	for _, line := range strings.Split(strings.TrimSpace(output), "\n") {
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "\t", 4)
		if len(parts) < 4 {
			continue
		}
		name := parts[0]
		if name == "" || name == "." {
			continue
		}

		var size int64
		fmt.Sscanf(parts[1], "%d", &size)

		isDir := parts[3] == "d"

		filePath := basePath
		if !strings.HasSuffix(filePath, "/") {
			filePath += "/"
		}
		filePath += name

		files = append(files, domain.FileInfo{
			Name:    name,
			Path:    filePath,
			Size:    size,
			IsDir:   isDir,
			ModTime: parts[2],
		})
	}
	return files
}

func parseLSOutput(basePath, output string) []domain.FileInfo {
	var files []domain.FileInfo
	for _, line := range strings.Split(strings.TrimSpace(output), "\n") {
		if line == "" || strings.HasPrefix(line, "total") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 9 {
			continue
		}
		name := strings.Join(fields[8:], " ")
		if name == "." || name == ".." {
			continue
		}

		var size int64
		fmt.Sscanf(fields[4], "%d", &size)

		isDir := fields[0][0] == 'd'

		filePath := basePath
		if !strings.HasSuffix(filePath, "/") {
			filePath += "/"
		}
		filePath += name

		files = append(files, domain.FileInfo{
			Name:    name,
			Path:    filePath,
			Size:    size,
			IsDir:   isDir,
			ModTime: fields[5] + " " + fields[6] + " " + fields[7],
		})
	}
	return files
}

func (e *DockerEngine) ReadFile(ctx context.Context, containerID string, path string) (io.ReadCloser, error) {
	reader, _, err := e.client.CopyFromContainer(ctx, containerID, path)
	if err != nil {
		return nil, fmt.Errorf("copy from container: %w", err)
	}

	// CopyFromContainer returns a tar stream. Extract the single file.
	tr := tar.NewReader(reader)
	_, err = tr.Next()
	if err != nil {
		reader.Close()
		return nil, fmt.Errorf("reading tar header: %w", err)
	}

	return &tarFileReader{
		Reader: tr,
		closer: reader,
	}, nil
}

type tarFileReader struct {
	io.Reader
	closer io.Closer
}

func (t *tarFileReader) Close() error {
	return t.closer.Close()
}

func (e *DockerEngine) WriteFile(ctx context.Context, containerID string, path string, content io.Reader) error {
	// Build a tar archive with the single file
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)

	data, err := io.ReadAll(content)
	if err != nil {
		return fmt.Errorf("reading content: %w", err)
	}

	// Extract directory and filename from path
	dir, fileName := splitPath(path)

	hdr := &tar.Header{
		Name: fileName,
		Mode: 0644,
		Size: int64(len(data)),
	}
	if err := tw.WriteHeader(hdr); err != nil {
		return fmt.Errorf("writing tar header: %w", err)
	}
	if _, err := tw.Write(data); err != nil {
		return fmt.Errorf("writing tar body: %w", err)
	}
	if err := tw.Close(); err != nil {
		return fmt.Errorf("closing tar: %w", err)
	}

	if err := e.client.CopyToContainer(ctx, containerID, dir, &buf, container.CopyToContainerOptions{}); err != nil {
		return fmt.Errorf("copy to container: %w", err)
	}

	return nil
}

// ExtractArchive extracts an uncompressed tar stream into destDir inside the
// container. The destination directory is created first (CopyToContainer
// requires it to exist), then Docker extracts the tar tree natively.
func (e *DockerEngine) ExtractArchive(ctx context.Context, containerID, destDir string, tarStream io.Reader) error {
	// CopyToContainer requires the destination directory to already exist.
	mkdir, err := e.Exec(ctx, containerID, domain.ExecRequest{
		Command: []string{"mkdir", "-p", destDir},
	})
	if err != nil {
		return fmt.Errorf("create dest dir: %w", err)
	}
	// Drain to wait for completion, then close.
	io.Copy(io.Discard, mkdir) //nolint:errcheck // best-effort drain
	mkdir.Close()

	if err := e.client.CopyToContainer(ctx, containerID, destDir, tarStream, container.CopyToContainerOptions{}); err != nil {
		return fmt.Errorf("copy to container: %w", err)
	}
	return nil
}

func splitPath(path string) (dir, file string) {
	idx := strings.LastIndex(path, "/")
	if idx < 0 {
		return "/", path
	}
	dir = path[:idx]
	if dir == "" {
		dir = "/"
	}
	file = path[idx+1:]
	return
}

// SnapshotContainer commits the container's current filesystem state to a local
// Docker image tagged as "haas-snapshots:{snapshotID}". Returns the image ID.
func (e *DockerEngine) SnapshotContainer(ctx context.Context, containerID, snapshotID string) (string, error) {
	ref := "haas-snapshots:" + snapshotID
	resp, err := e.client.ContainerCommit(ctx, containerID, container.CommitOptions{
		Reference: ref,
		Pause:     true, // pause the container briefly during commit for consistency
		Comment:   "HaaS snapshot " + snapshotID,
	})
	if err != nil {
		return "", fmt.Errorf("container commit: %w", err)
	}
	e.logger.Info("snapshot created", "snapshot_id", snapshotID, "image_id", resp.ID[:16], "ref", ref)
	return resp.ID, nil
}

// DeleteSnapshotImage removes the local Docker image for a snapshot.
func (e *DockerEngine) DeleteSnapshotImage(ctx context.Context, imageID string) error {
	_, err := e.client.ImageRemove(ctx, imageID, image.RemoveOptions{Force: true})
	if err != nil {
		return fmt.Errorf("image remove: %w", err)
	}
	e.logger.Info("snapshot image deleted", "image_id", imageID[:16])
	return nil
}

// DemuxDockerStream reads Docker's multiplexed stream format and calls the
// handler for each chunk. The Docker stream header is 8 bytes:
// [stream_type(1)][0(3)][size(4 big-endian)]
func DemuxDockerStream(reader io.Reader, handler func(stream string, data []byte) error) error {
	header := make([]byte, 8)
	for {
		_, err := io.ReadFull(reader, header)
		if err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}

		streamType := "stdout"
		if header[0] == 2 {
			streamType = "stderr"
		}

		size := binary.BigEndian.Uint32(header[4:8])
		payload := make([]byte, size)
		if _, err := io.ReadFull(reader, payload); err != nil {
			return err
		}

		if err := handler(streamType, payload); err != nil {
			return err
		}
	}
}
