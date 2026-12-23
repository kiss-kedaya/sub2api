//go:build !unix

package openaivideo

import (
	"os/exec"
	"time"
)

func configureBridgeCommandProcessGroup(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	cmd.Cancel = func() error {
		return killBridgeCommandProcessTree(cmd)
	}
	cmd.WaitDelay = 2 * time.Second
}

func killBridgeCommandProcessTree(cmd *exec.Cmd) error {
	if cmd == nil || cmd.Process == nil {
		return nil
	}
	return cmd.Process.Kill()
}
