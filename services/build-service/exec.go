package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const workspacePattern = "build-job-*"

// workspace is the temporary directory of one build.
type workspace struct {
	root string
	repo string // the cloned repository
	home string // empty HOME for git and docker
	logs io.Writer
}

func newWorkspace(logs io.Writer) (*workspace, error) {
	root, err := os.MkdirTemp("", workspacePattern)
	if err != nil {
		return nil, err
	}
	w := &workspace{root: root, repo: filepath.Join(root, "repo"), home: filepath.Join(root, "home"), logs: logs}
	for _, dir := range []string{w.repo, w.home} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			w.remove()
			return nil, err
		}
	}
	return w, nil
}

func (w *workspace) remove() {
	if err := os.RemoveAll(w.root); err != nil {
		fmt.Fprintln(os.Stderr, "cannot remove workspace:", err)
	}
}

// removeOldWorkspaces deletes what is left after a crash.
func removeOldWorkspaces() {
	old, _ := filepath.Glob(filepath.Join(os.TempDir(), workspacePattern))
	for _, dir := range old {
		_ = os.RemoveAll(dir)
	}
}

// run executes a command in the repository and copies its output to the build log.
// The arguments are passed as a list, never through a shell.
func (w *workspace) run(ctx context.Context, name string, args ...string) error {
	fmt.Fprintf(w.logs, "$ %s %s\n", name, strings.Join(args, " "))

	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = w.repo
	// Built from scratch: the variables of the platform must not reach the build.
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + w.home,
		"DOCKER_BUILDKIT=1",
		"GIT_TERMINAL_PROMPT=0", // fail instead of asking a password for a private repository
	}
	cmd.Stdout = w.logs
	cmd.Stderr = w.logs
	// git and docker start child processes. On cancel the whole process group is
	// killed, and WaitDelay makes sure Run returns even if something survives.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 5 * time.Second

	return cmd.Run()
}

// retryPauses are the waits before the second and the third attempt.
var retryPauses = []time.Duration{2 * time.Second, 5 * time.Second}

// runWithRetries is run for commands that may fail because of the network.
func (w *workspace) runWithRetries(ctx context.Context, name string, args ...string) error {
	err := w.run(ctx, name, args...)
	for _, pause := range retryPauses {
		if err == nil || ctx.Err() != nil {
			break
		}
		fmt.Fprintf(w.logs, "%v, will retry in %s\n", err, pause)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(pause):
		}
		err = w.run(ctx, name, args...)
	}
	return err
}
