// Package runtime provides the DockerDriver implementation of the Driver
// interface. It runs Sites as Docker containers on the agent node, using
// the docker CLI via os/exec.
package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"time"
)

// DockerDriver runs Sites as Docker containers.
type DockerDriver struct{}

func NewDockerDriver() (*DockerDriver, error) {
	return &DockerDriver{}, nil
}

// Apply pulls the image (if needed), creates and starts the container, and
// waits for it to become healthy. Volumes in spec.Volumes are ensured to
// exist on the node and mounted into the container.
func (d *DockerDriver) Apply(ctx context.Context, spec SiteRuntimeSpec) (ApplyResult, error) {
	containerName := siteContainerName(spec.SiteID)

	// Pull the image if not present locally.
	if _, err := exec.CommandContext(ctx, "docker", "image", "inspect", spec.Image).CombinedOutput(); err != nil {
		out, err := exec.CommandContext(ctx, "docker", "pull", spec.Image).CombinedOutput()
		if err != nil {
			return ApplyResult{}, fmt.Errorf("pull image %q: %w: %s", spec.Image, err, out)
		}
	}

	// Remove any existing container with the same name.
	exec.CommandContext(ctx, "docker", "rm", "-f", containerName).Run() // nolint:errcheck

	// Build docker run args.
	args := []string{"run", "-d", "--name", containerName}
	if spec.UID > 0 {
		args = append(args, "--user", fmt.Sprintf("%d", spec.UID))
	}
	if spec.ReadOnlyRootFS {
		args = append(args, "--read-only")
	}
	if spec.Limits.MemMB > 0 {
		args = append(args, "--memory", fmt.Sprintf("%dmb", spec.Limits.MemMB))
	}
	if spec.Limits.Pids > 0 {
		args = append(args, "--pids-limit", fmt.Sprintf("%d", spec.Limits.Pids))
	}
	if spec.Port > 0 {
		args = append(args, "--publish", fmt.Sprintf("127.0.0.1:%d:%d", spec.Port, spec.Port))
	}
	// Mount the site's volumes: ensure each Docker volume exists, then bind
	// it at the requested path inside the container.
	for _, vm := range spec.Volumes {
		volName := VolumeName(spec.SiteID, vm.Name)
		if err := d.VolumeCreate(ctx, volName); err != nil {
			return ApplyResult{}, fmt.Errorf("volume %q: %w", vm.Name, err)
		}
		args = append(args, "--mount",
			fmt.Sprintf("type=volume,source=%s,target=%s", volName, vm.MountPath))
	}
	for k, v := range spec.Env {
		args = append(args, "--env", fmt.Sprintf("%s=%s", k, v))
	}
	args = append(args, spec.Image)
	args = append(args, spec.Command...)

	out, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput()
	if err != nil {
		return ApplyResult{}, fmt.Errorf("run container: %w: %s", err, out)
	}
	containerID := strings.TrimSpace(string(out))

	// Wait for health check if configured.
	if spec.Health != nil {
		if err := waitForHealthCLI(ctx, containerName, spec.Health); err != nil {
			return ApplyResult{ContainerIDs: []string{containerID}, Ready: false}, nil
		}
	}

	return ApplyResult{ContainerIDs: []string{containerID}, Ready: true}, nil
}

// VolumeCreate ensures a Docker volume named `name` exists, returning nil
// when it already exists.
func (d *DockerDriver) VolumeCreate(ctx context.Context, name string) error {
	if out, err := exec.CommandContext(ctx, "docker", "volume", "inspect", name).CombinedOutput(); err == nil {
		return nil // already exists
	} else {
		_ = out
	}
	out, err := exec.CommandContext(ctx, "docker", "volume", "create", "--name", name).CombinedOutput()
	if err != nil {
		return fmt.Errorf("create volume %q: %w: %s", name, err, out)
	}
	return nil
}

// VolumeRemove removes a Docker volume. It fails while a container still
// mounts the volume, so callers must detach first.
func (d *DockerDriver) VolumeRemove(ctx context.Context, name string) error {
	out, err := exec.CommandContext(ctx, "docker", "volume", "rm", name).CombinedOutput()
	if err != nil {
		return fmt.Errorf("remove volume %q: %w: %s", name, err, out)
	}
	return nil
}

// VolumeName namespaces a logical volume name per site so two sites can
// reuse the same name on one node without clashing on Docker's
// node-global volume namespace.
func VolumeName(siteID, name string) string {
	return "dpd-vol-" + siteID + "-" + name
}

// Rollback stops the site's current container and starts the previous
// revision's image as the site's container. The previous image is pulled
// if it is not present on the node.
func (d *DockerDriver) Rollback(ctx context.Context, siteID, image string) error {
	if image == "" {
		return errors.New("rollback: image is required")
	}
	name := siteContainerName(siteID)

	// Stop and remove the current container, if any. Failures are ignored:
	// the container may not exist, and rm -f covers both cases.
	exec.CommandContext(ctx, "docker", "stop", name).Run()     // nolint:errcheck
	exec.CommandContext(ctx, "docker", "rm", "-f", name).Run() // nolint:errcheck

	args := []string{"run", "-d", "--name", name, image}
	out, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("start rollback image %q: %w: %s", image, err, out)
	}
	return nil
}

// Remove stops and removes the container for a site.
func (d *DockerDriver) Remove(ctx context.Context, siteID string) error {
	name := siteContainerName(siteID)
	if _, err := exec.CommandContext(ctx, "docker", "inspect", "--type=container", name).CombinedOutput(); err != nil {
		return nil // container doesn't exist
	}
	exec.CommandContext(ctx, "docker", "stop", name).Run()      // nolint:errcheck
	return exec.CommandContext(ctx, "docker", "rm", name).Run() // nolint:errcheck
}

// Logs returns a stream of container logs for a site.
func (d *DockerDriver) Logs(ctx context.Context, siteID string, opts LogOptions) (io.ReadCloser, error) {
	name := siteContainerName(siteID)
	args := []string{"logs"}
	if opts.Follow {
		args = append(args, "--follow")
	}
	if opts.Tail > 0 {
		args = append(args, "--tail", fmt.Sprintf("%d", opts.Tail))
	}
	args = append(args, name)
	cmd := exec.CommandContext(ctx, "docker", args...)
	reader, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return reader, nil
}

// Stats returns a single stats sample for a site's container.
func (d *DockerDriver) Stats(ctx context.Context, siteID string) (<-chan StatsSample, error) {
	name := siteContainerName(siteID)
	out, err := exec.CommandContext(ctx, "docker", "stats", "--no-stream", "--format", "json", name).CombinedOutput()
	if err != nil {
		return nil, err
	}
	var raw struct {
		Name       string  `json:"Name"`
		ID         string  `json:"ID"`
		MemBytes   int64   `json:"MemBytes"`
		CPUPercNum float64 `json:"CPUPerc"`
	}
	_ = json.Unmarshal(out, &raw)
	outChan := make(chan StatsSample, 1)
	outChan <- StatsSample{
		At:       time.Now(),
		CPUMilli: int64(raw.CPUPercNum * 10),
		MemBytes: raw.MemBytes,
	}
	close(outChan)
	return outChan, nil
}

// Exec runs a command inside a site's container.
func (d *DockerDriver) Exec(ctx context.Context, siteID string, cmd []string) (ExecResult, error) {
	name := siteContainerName(siteID)
	args := append([]string{"exec"}, name)
	args = append(args, cmd...)
	ecmd := exec.CommandContext(ctx, "docker", args...)
	var out, errOut strings.Builder
	ecmd.Stdout = &out
	ecmd.Stderr = &errOut
	if err := ecmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return ExecResult{ExitCode: exitErr.ExitCode(), Output: []byte(out.String())}, nil
		}
		return ExecResult{}, err
	}
	return ExecResult{ExitCode: 0, Output: []byte(out.String())}, nil
}

// Events subscribes to Docker events and emits RuntimeEvents.
func (d *DockerDriver) Events(ctx context.Context) (<-chan RuntimeEvent, error) {
	cmd := exec.CommandContext(ctx, "docker", "events", "--format", "json")
	reader, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	out := make(chan RuntimeEvent)
	go func() {
		defer close(out)
		defer reader.Close()
		dec := json.NewDecoder(reader)
		for {
			select {
			case <-ctx.Done():
				return
			default:
			}
			var evt struct {
				Type     string              `json:"Type"`
				Action   string              `json:"Action"`
				Actor    struct{ ID string } `json:"Actor"`
				TimeNano int64               `json:"timeNano"`
			}
			if err := dec.Decode(&evt); err != nil {
				return
			}
			if evt.Type != "container" {
				continue
			}
			re := RuntimeEvent{SiteID: evt.Actor.ID, At: time.Unix(0, evt.TimeNano)}
			switch evt.Action {
			case "start":
				re.Kind = "start"
			case "stop", "die":
				re.Kind = "stop"
			case "oom":
				re.Kind = "oom"
			case "health_status":
				re.Kind = "health_status"
			case "restart":
				re.Kind = "restart"
			default:
				continue
			}
			out <- re
		}
	}()
	return out, nil
}

// ---- helpers --------------------------------------------------------------

func siteContainerName(siteID string) string {
	return "dpd-site-" + siteID
}

func waitForHealthCLI(ctx context.Context, containerName string, health *Health) error {
	deadline := time.Now().Add(30 * time.Second)
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		out, err := exec.CommandContext(ctx, "docker", "inspect", "--format", "{{.State.Health.Status}}", containerName).CombinedOutput()
		status := strings.TrimSpace(string(out))
		if err == nil {
			switch status {
			case "healthy":
				return nil
			case "unhealthy":
				return errors.New("container unhealthy")
			}
		}
		if time.Now().After(deadline) {
			return errors.New("health check timeout")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}
