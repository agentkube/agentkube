//go:build !windows

package handlers

import "os/exec"

func shellForTest(line string) *exec.Cmd {
	return exec.Command("sh", "-c", line)
}
