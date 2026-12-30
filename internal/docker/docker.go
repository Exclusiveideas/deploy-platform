// Package docker runs the docker command for us. It's the only package that
// knows how containers are built, started and removed.
package docker

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sort"
	"strings"
	"time"
)

// Label marks our containers, so we never touch anyone else's.
const Label = "deploy-platform"

type Docker struct {
	// Network is the Docker network we share with the apps. When it's empty, we
	// run outside Docker and reach each app through a port on this computer.
	Network string
	// Builder is the builder with memory and processor limits. Empty means
	// Docker's normal builder, which has none.
	Builder string
}

// run returns what the command printed, or an error that includes its complaint.
func run(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "docker", args...)
	var out, problem bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &problem
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("docker %s: %w: %s", args[0], err, strings.TrimSpace(problem.String()))
	}
	return strings.TrimSpace(out.String()), nil
}

// MakeBuilder creates the limited builder if it isn't there yet. A heavy build
// then runs out of its own memory instead of taking it from the live apps.
func (d Docker) MakeBuilder(ctx context.Context, memory string) error {
	if d.Builder == "" {
		return nil
	}
	if _, err := run(ctx, "buildx", "inspect", d.Builder); err == nil {
		return nil
	}
	_, err := run(ctx, "buildx", "create", "--name", d.Builder, "--driver", "docker-container",
		"--driver-opt", "memory="+memory+",memory-swap="+memory+",cpu-period=100000,cpu-quota=100000")
	return err
}

// Build turns a folder into an image and passes on each line of output.
func (d Docker) Build(ctx context.Context, dir, image string, line func(string)) error {
	args := []string{"buildx", "build", "--progress=plain", "--load", "-t", image, "--label", Label + "=yes"}
	if d.Builder != "" {
		args = append(args, "--builder", d.Builder)
	}
	return Stream(exec.CommandContext(ctx, "docker", append(args, dir)...), line)
}

// Stream runs a command and passes on each line it prints.
func Stream(cmd *exec.Cmd, line func(string)) error {
	r, w := io.Pipe()
	cmd.Stdout, cmd.Stderr = w, w
	cmd.WaitDelay = 5 * time.Second
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() {
		err := cmd.Wait()
		_ = w.Close()
		done <- err
	}()
	lines := bufio.NewReaderSize(r, 4096)
	for {
		// A line longer than the buffer arrives in pieces, which is fine for a log.
		b, _, err := lines.ReadLine()
		if err != nil {
			break
		}
		line(string(b))
	}
	return <-done
}

type App struct {
	Name, Image string
	Port        int
	Env         map[string]string
	Memory      string // such as 512m
	Storage     string // the volume that the app sees as StoragePath
}

// StoragePath is where an app can keep files. Everything else in its container
// is gone when a new version takes over.
const StoragePath = "/storage"

// Start runs an app and returns the address where we can reach it.
func (d Docker) Start(ctx context.Context, a App) (string, error) {
	// Settings go through a file, because command lines are visible to every
	// program on the server and settings may hold passwords.
	f, err := os.CreateTemp("", "env")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name()) //nolint:errcheck // a leftover empty temporary file does no harm
	keys := make([]string, 0, len(a.Env))
	for k := range a.Env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if _, err := fmt.Fprintf(f, "%s=%s\n", k, a.Env[k]); err != nil {
			return "", err
		}
	}
	if err := f.Close(); err != nil {
		return "", err
	}
	args := []string{"run", "-d", "--name", a.Name, "--label", Label + "=yes", "--env-file", f.Name(),
		"-e", fmt.Sprint("PORT=", a.Port), "--init",
		// Docker makes the volume the first time.
		"--mount", "type=volume,src=" + a.Storage + ",dst=" + StoragePath, "-e", "STORAGE_DIR=" + StoragePath,
		"--memory", a.Memory, "--memory-swap", a.Memory, "--cpus", "1", "--pids-limit", "256",
		"--security-opt", "no-new-privileges", "--log-opt", "max-size=5m", "--log-opt", "max-file=2"}
	if d.Network != "" {
		args = append(args, "--network", d.Network)
	} else {
		args = append(args, "-p", fmt.Sprint("127.0.0.1::", a.Port))
	}
	if _, err := run(ctx, append(args, a.Image)...); err != nil {
		return "", err
	}
	return d.Address(ctx, a.Name, a.Port)
}

// Address says where a running app can be reached. Without a shared network it
// can change each time the container starts.
func (d Docker) Address(ctx context.Context, name string, port int) (string, error) {
	if d.Network != "" {
		return fmt.Sprintf("%s:%d", name, port), nil
	}
	out, err := run(ctx, "port", name, fmt.Sprint(port))
	if err != nil {
		return "", err
	}
	first, _, _ := strings.Cut(out, "\n")
	if first == "" {
		return "", errors.New("the app stopped as soon as it started")
	}
	return first, nil
}

func (d Docker) Running(ctx context.Context, name string) bool {
	out, err := run(ctx, "inspect", "-f", "{{.State.Running}}", name)
	return err == nil && out == "true"
}

func (d Docker) Restart(ctx context.Context, name string) error {
	_, err := run(ctx, "restart", "-t", "5", name)
	return err
}

// Remove stops an app politely, giving it ten seconds to finish, and deletes
// its container. It's fine if the container is already gone.
func (d Docker) Remove(ctx context.Context, name string) error {
	if name == "" {
		return nil
	}
	_, _ = run(ctx, "stop", "-t", "10", name)
	_, err := run(ctx, "rm", "-f", name)
	if err != nil && strings.Contains(err.Error(), "No such container") {
		return nil
	}
	return err
}

// RemoveStorage deletes a volume and every file in it. A container that is just
// stopping can hold on to it for a moment, so we try a few times.
func (d Docker) RemoveStorage(ctx context.Context, name string) error {
	for try := 1; ; try++ {
		_, err := run(ctx, "volume", "rm", "-f", name)
		if err == nil || try == 20 {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(time.Second):
		}
	}
}

func (d Docker) RemoveImage(ctx context.Context, image string) error {
	_, err := run(ctx, "rmi", image)
	return err
}

// Output returns the last lines an app printed.
func (d Docker) Output(ctx context.Context, name string, lines int) (string, error) {
	out, err := exec.CommandContext(ctx, "docker", "logs", "--tail", fmt.Sprint(lines), name).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("docker logs: %w", err)
	}
	return string(out), nil
}
