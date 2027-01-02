//go:build !windows

package handlers

import (
	"fmt"
	"os/exec"
	"runtime"
	"strings"
)

// terminalCommand opens a new terminal window that runs command and stays open.
func terminalCommand(command string) (*exec.Cmd, error) {
	switch runtime.GOOS {
	case "darwin":
		// AppleScript types the command into a new Terminal window
		escaped := strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(command)
		script := fmt.Sprintf("tell application \"Terminal\" to do script \"%s\"", escaped)
		return exec.Command("osascript", "-e", script), nil

	case "linux":
		return linuxTerminalCommand(command + "; exec bash")

	default:
		return nil, fmt.Errorf("unsupported operating system: %s", runtime.GOOS)
	}
}

// linuxTerminalCommand uses the first terminal it finds.
func linuxTerminalCommand(script string) (*exec.Cmd, error) {
	for _, terminal := range []string{"gnome-terminal", "konsole", "xterm", "terminator", "xfce4-terminal"} {
		if _, err := exec.LookPath(terminal); err != nil {
			continue
		}

		switch terminal {
		case "gnome-terminal":
			return exec.Command(terminal, "--", "bash", "-c", script), nil
		case "konsole":
			return exec.Command(terminal, "-e", "bash", "-c", script), nil
		default:
			quoted, err := quoteForShell(script, runtime.GOOS)
			if err != nil {
				return nil, err
			}
			return exec.Command(terminal, "-e", "bash -c "+quoted), nil
		}
	}

	return nil, fmt.Errorf("no supported terminal emulator found")
}
