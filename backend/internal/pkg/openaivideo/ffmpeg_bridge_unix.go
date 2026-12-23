//go:build unix

package openaivideo

import (
	"errors"
	"os/exec"
	"syscall"
	"time"
)

func configureBridgeCommandProcessGroup(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		return killBridgeCommandProcessTree(cmd)
	}
	cmd.WaitDelay = 2 * time.Second
}

func killBridgeCommandProcessTree(cmd *exec.Cmd) error {
	if cmd == nil || cmd.Process == nil || cmd.Process.Pid <= 0 {
		return nil
	}
	err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	if errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return err
}
