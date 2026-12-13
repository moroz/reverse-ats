//go:build windows

package apply

import "os/exec"

func detachProcess(cmd *exec.Cmd) {}
