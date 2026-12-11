package process

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
)

type Status string

const (
	StatusSucceeded Status = "succeeded"
	StatusFailed    Status = "failed"
	StatusTimeout   Status = "timeout"
	StatusCancelled Status = "cancelled"
)

type Request struct {
	Command      []string
	Dir          string
	Env          []string
	StdoutPath   string
	StderrPath   string
	Timeout      time.Duration
	OnStdoutLine func(string)
}

type Result struct {
	Status     Status
	ExitCode   int
	StartedAt  time.Time
	FinishedAt time.Time
	Error      error
}

func Run(ctx context.Context, request Request) (Result, error) {
	if len(request.Command) == 0 {
		return Result{}, errors.New("execution command is empty")
	}
	if request.Timeout < 0 {
		return Result{}, errors.New("timeout must not be negative")
	}
	if request.StdoutPath == "" || request.StderrPath == "" {
		return Result{}, errors.New("stdout and stderr destinations are required")
	}
	if err := os.MkdirAll(filepath.Dir(request.StdoutPath), 0o755); err != nil {
		return Result{}, fmt.Errorf("could not create stdout directory: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(request.StderrPath), 0o755); err != nil {
		return Result{}, fmt.Errorf("could not create stderr directory: %w", err)
	}

	stdout, err := os.Create(request.StdoutPath)
	if err != nil {
		return Result{}, fmt.Errorf("could not create stdout file: %w", err)
	}
	defer stdout.Close()
	stderr, err := os.Create(request.StderrPath)
	if err != nil {
		return Result{}, fmt.Errorf("could not create stderr file: %w", err)
	}
	defer stderr.Close()

	runContext := ctx
	cancel := func() {}
	if request.Timeout > 0 {
		runContext, cancel = context.WithTimeout(ctx, request.Timeout)
	}
	defer cancel()
	command := exec.CommandContext(runContext, request.Command[0], request.Command[1:]...)
	command.Dir = request.Dir
	command.Env = append(os.Environ(), request.Env...)
	var lineTap *lineCallbackWriter
	if request.OnStdoutLine != nil {
		lineTap = &lineCallbackWriter{onLine: request.OnStdoutLine}
		command.Stdout = io.MultiWriter(stdout, lineTap)
	} else {
		command.Stdout = stdout
	}
	command.Stderr = stderr
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
	command.Cancel = func() error {
		killProcessGroup(command.Process)
		return nil
	}

	startedAt := time.Now().UTC()
	err = command.Run()
	if lineTap != nil {
		lineTap.Flush()
	}
	result := Result{Status: StatusSucceeded, StartedAt: startedAt, FinishedAt: time.Now().UTC(), Error: err}
	switch {
	case ctx.Err() != nil:
		result.Status = StatusCancelled
		result.Error = ctx.Err()
	case request.Timeout > 0 && errors.Is(runContext.Err(), context.DeadlineExceeded):
		result.Status = StatusTimeout
		result.Error = context.DeadlineExceeded
	case err != nil:
		result.Status = StatusFailed
	}
	result.ExitCode = exitCode(result.Error)
	return result, nil
}

func killProcessGroup(process *os.Process) {
	if process == nil {
		return
	}
	KillTree(process.Pid)
}

func exitCode(err error) int {
	if err == nil {
		return 0
	}
	var exitError *exec.ExitError
	if errors.As(err, &exitError) {
		return exitError.ExitCode()
	}
	return -1
}

const maxStdoutCallbackLineBytes = 64 << 10

type lineCallbackWriter struct {
	onLine   func(string)
	buf      bytes.Buffer
	overflow bool
}

func (w *lineCallbackWriter) Write(p []byte) (int, error) {
	n := len(p)
	for len(p) > 0 {
		idx := bytes.IndexByte(p, '\n')
		if idx < 0 {
			w.appendChunk(p)
			break
		}
		w.appendChunk(p[:idx])
		w.emit()
		p = p[idx+1:]
	}
	return n, nil
}

func (w *lineCallbackWriter) appendChunk(chunk []byte) {
	if w.overflow {
		return
	}
	if w.buf.Len()+len(chunk) > maxStdoutCallbackLineBytes {
		w.buf.Reset()
		w.overflow = true
		return
	}
	w.buf.Write(chunk)
}

func (w *lineCallbackWriter) Flush() {
	if w.overflow {
		w.overflow = false
		w.buf.Reset()
		return
	}
	if w.buf.Len() > 0 {
		w.emit()
	}
}

func (w *lineCallbackWriter) emit() {
	if w.overflow {
		w.overflow = false
		w.buf.Reset()
		return
	}
	line := w.buf.String()
	w.buf.Reset()
	if len(line) > 0 && line[len(line)-1] == '\r' {
		line = line[:len(line)-1]
	}
	w.onLine(line)
}
