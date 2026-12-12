package core

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// Runner runs an external command and returns its stdout. Implementations must
// return stderr in the error so callers can surface it.
type Runner interface {
	Out(ctx context.Context, args ...string) ([]byte, error)
}

// ExecRunner runs one binary (gh or git) as a subprocess.
type ExecRunner struct {
	// Name is the executable: "gh" or "git".
	Name string
	// Dir is the working directory; empty means inherit.
	Dir string
	// Timeout bounds a single call (0 = 120s).
	Timeout time.Duration
}

func (e ExecRunner) Out(ctx context.Context, args ...string) ([]byte, error) {
	timeout := e.Timeout
	if timeout == 0 {
		timeout = 120 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, e.Name, args...)
	cmd.Dir = e.Dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		if msg == "" {
			msg = err.Error()
		}
		return stdout.Bytes(), fmt.Errorf("%s %s: %s", e.Name, strings.Join(args, " "), firstLines(msg, 4))
	}
	return stdout.Bytes(), nil
}

func firstLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = lines[:n]
	}
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = strings.TrimSpace(l)
	}
	return strings.Join(out, " | ")
}
