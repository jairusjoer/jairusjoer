//go:build !windows

package proc

import (
	"os/exec"
	"syscall"
)

// run runs cmd in its own session, without a terminal. Its process group is
// killed on cancel and again once the program exits.
func run(cmd *exec.Cmd) error {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	kill := func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.Cancel = kill
	err := cmd.Run()
	if cmd.Process != nil {
		_ = kill()
	}
	return err
}
