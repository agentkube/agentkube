package handlers

import (
	"os/exec"
	"syscall"
)

// terminalCommand opens a new terminal window that runs command and stays open.
func terminalCommand(command string) (*exec.Cmd, error) {
	return rawCommandLine("cmd.exe /C start cmd.exe /K " + command), nil
}

// rawCommandLine runs a line that is already quoted. Go would put a backslash before each
// quote, which cmd.exe does not understand.
func rawCommandLine(line string) *exec.Cmd {
	cmd := exec.Command("cmd.exe")
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: line}
	return cmd
}
