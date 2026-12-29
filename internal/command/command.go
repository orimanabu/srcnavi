// Package command runs external programs and streams their output line by line.
package command

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"time"
)

const (
	// maxLine bounds the bytes kept from one output line; the rest is dropped.
	maxLine = 64 << 10
	// maxStderr bounds the error output kept for messages.
	maxStderr = 4 << 10
)

// Runner runs external programs with a limit on how many run at once.
type Runner struct {
	slots chan struct{}
}

// NewRunner returns a Runner that allows at most limit concurrent programs.
func NewRunner(limit int) *Runner {
	return &Runner{slots: make(chan struct{}, limit)}
}

// Cmd describes a program to run. No shell is involved.
type Cmd struct {
	Dir  string
	Env  []string
	Name string
	Args []string
	// Stdin is optional.
	Stdin io.Reader
}

// ExitError reports a program that finished with a non-zero status.
type ExitError struct {
	Name   string
	Code   int
	Stderr string
}

func (e *ExitError) Error() string {
	return fmt.Sprintf("%s: exit status %d: %s", e.Name, e.Code, e.Stderr)
}

// Lines runs c and calls fn for each output line, without the newline. The
// slice passed to fn is only valid during the call. When fn returns false the
// program is killed and Lines returns nil. Cancelling ctx also kills it.
func (r *Runner) Lines(ctx context.Context, c Cmd, fn func(line []byte) bool) error {
	select {
	case r.slots <- struct{}{}:
		defer func() { <-r.slots }()
	case <-ctx.Done():
		return ctx.Err()
	}

	runCtx, kill := context.WithCancel(ctx)
	defer kill()
	cmd := exec.CommandContext(runCtx, c.Name, c.Args...)
	cmd.Dir = c.Dir
	cmd.Env = c.Env
	cmd.Stdin = c.Stdin
	cmd.WaitDelay = time.Second
	stderr := &limitedBuffer{max: maxStderr}
	cmd.Stderr = stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}

	stopped, readErr := readLines(stdout, fn)
	if stopped || readErr != nil {
		kill()
	}
	waitErr := cmd.Wait()
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case stopped:
		return nil
	case readErr != nil:
		return readErr
	}
	var exit *exec.ExitError
	if errors.As(waitErr, &exit) {
		return &ExitError{Name: c.Name, Code: exit.ExitCode(), Stderr: strings.TrimSpace(stderr.String())}
	}
	return waitErr
}

func readLines(r io.Reader, fn func([]byte) bool) (stopped bool, err error) {
	br := bufio.NewReaderSize(r, 32<<10)
	var long []byte
	for {
		part, more, err := br.ReadLine()
		if err == io.EOF {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		line := part
		if more || len(long) > 0 {
			if room := maxLine - len(long); room > 0 {
				long = append(long, part[:min(room, len(part))]...)
			}
			if more {
				continue
			}
			line = long
		}
		if !fn(line) {
			return true, nil
		}
		long = long[:0]
	}
}

type limitedBuffer struct {
	bytes.Buffer
	max int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if room := b.max - b.Len(); room > 0 {
		b.Buffer.Write(p[:min(room, len(p))])
	}
	return len(p), nil
}
