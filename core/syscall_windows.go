package core

import (
	"errors"
	"os"
	"os/exec"
	"os/signal"
)

const (
	restartParentEnv = "PB_RESTART_PARENT"
	restartExitCode  = 75
)

// execve emulates the execve(2) system call because it is not available on Windows.
//
// The current process starts argv0 as a child process and remains as its parent
// (so that a console or a service manager can continue to control it).
// The next restarts only exit the child and its parent starts it again.
//
// ponytail: if the parent is force killed the child keeps running, use a job object if it becomes a problem.
func execve(argv0 string, argv []string, envv []string) error {
	if os.Getenv(restartParentEnv) != "" {
		os.Exit(restartExitCode)
	}

	// Ctrl+C is sent to the child too, so wait for it to exit first
	signal.Ignore(os.Interrupt)

	for {
		cmd := &exec.Cmd{
			Path:   argv0,
			Args:   argv,
			Env:    append(envv, restartParentEnv+"=1"),
			Stdin:  os.Stdin,
			Stdout: os.Stdout,
			Stderr: os.Stderr,
		}

		if err := cmd.Run(); err != nil {
			var exitErr *exec.ExitError
			if !errors.As(err, &exitErr) {
				return err // failed to start
			}
		}

		if code := cmd.ProcessState.ExitCode(); code != restartExitCode {
			os.Exit(code)
		}
	}
}
