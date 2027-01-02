package handlers

import "os/exec"

// shellForTest reads the line twice, as "start cmd.exe" does, but opens no window.
func shellForTest(line string) *exec.Cmd {
	return rawCommandLine("cmd.exe /C cmd.exe /C " + line)
}
