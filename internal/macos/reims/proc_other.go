//go:build !windows

package reims

import "os/exec"

func configureCmd(cmd *exec.Cmd) {}
