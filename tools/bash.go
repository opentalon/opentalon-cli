package tools

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// Runner executes shell commands in the workdir.
type Runner struct {
	Shell     string
	Dir       string
	Env       []string
	OutputDir string // full output of truncated runs is written here
}

// BashResult is the outcome of one command.
type BashResult struct {
	Output         string  `json:"output"`
	Truncated      bool    `json:"truncated"`
	FullOutputPath string  `json:"full_output_path,omitempty"`
	ExitCode       int     `json:"exit_code"`
	TimedOut       bool    `json:"timed_out,omitempty"`
	WallTime       float64 `json:"wall_time_seconds"`
	totalLines     int
	shownLines     int
	timeout        time.Duration
}

// Run executes command with `<shell> -c`. The command runs in its own
// process group, and the whole group is killed when the timeout expires or
// ctx is cancelled, so background children do not outlive the call.
func (r *Runner) Run(ctx context.Context, command string, timeout time.Duration) (BashResult, error) {
	if strings.TrimSpace(command) == "" {
		return BashResult{}, errors.New("command is empty")
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var out bytes.Buffer
	cmd := exec.CommandContext(ctx, r.Shell, "-c", command)
	cmd.Dir = r.Dir
	cmd.Env = r.Env
	cmd.Stdout = &out
	cmd.Stderr = &out
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	// A detached grandchild can keep the output pipe open after the shell
	// exits; stop waiting for it shortly after.
	cmd.WaitDelay = time.Second

	start := time.Now()
	err := cmd.Run()
	res := BashResult{WallTime: time.Since(start).Seconds(), timeout: timeout}

	var exitErr *exec.ExitError
	switch {
	case err == nil:
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		res.TimedOut = true
		res.ExitCode = 128 + int(syscall.SIGKILL)
	case ctx.Err() != nil:
		return BashResult{}, ctx.Err()
	case errors.As(err, &exitErr):
		res.ExitCode = exitCode(exitErr)
	case errors.Is(err, exec.ErrWaitDelay):
		// The shell finished; only a background child held the pipe.
	default:
		return BashResult{}, fmt.Errorf("run command: %w", err)
	}

	full := out.String()
	t := Tail(full, MaxLines, MaxBytes)
	res.Output, res.Truncated = t.Content, t.Truncated
	res.totalLines, res.shownLines = t.TotalLines, t.OutputLines
	if t.Truncated {
		path, werr := r.saveOutput(full)
		if werr == nil {
			res.FullOutputPath = path
		}
	}
	return res, nil
}

func exitCode(e *exec.ExitError) int {
	if ws, ok := e.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		return 128 + int(ws.Signal())
	}
	return e.ExitCode()
}

func (r *Runner) saveOutput(s string) (string, error) {
	if err := os.MkdirAll(r.OutputDir, 0o755); err != nil {
		return "", err
	}
	var b [4]byte
	_, _ = rand.Read(b[:])
	name := time.Now().Format("20060102-150405") + "-" + hex.EncodeToString(b[:]) + ".log"
	path := filepath.Join(r.OutputDir, name)
	return path, os.WriteFile(path, []byte(s), 0o644)
}

// Text renders the result for the model: the output followed by a status
// line and, when cut, where to find the rest.
func (b BashResult) Text() string {
	var sb strings.Builder
	if b.Output == "" {
		sb.WriteString("(no output)")
	} else {
		sb.WriteString(b.Output)
	}
	sb.WriteString("\n\n")
	if b.Truncated {
		fmt.Fprintf(&sb, "[Output truncated: showing the last %d of %d lines.", b.shownLines, b.totalLines)
		if b.FullOutputPath != "" {
			fmt.Fprintf(&sb, " Full output: %s", b.FullOutputPath)
		}
		sb.WriteString("]\n")
	}
	if b.TimedOut {
		fmt.Fprintf(&sb, "[Command timed out after %s and was killed]\n", b.timeout)
	}
	fmt.Fprintf(&sb, "[exit code %d, %.1fs]", b.ExitCode, b.WallTime)
	return sb.String()
}
