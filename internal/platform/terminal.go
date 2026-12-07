package platform

import "os/exec"

// terminals are a Linux desktop's terminal programs, in the order they are
// tried, with the arguments that come before the command to run in one.
var terminals = []struct {
	name string
	args []string
}{
	{"xdg-terminal-exec", nil},
	{"x-terminal-emulator", []string{"-e"}},
	{"gnome-terminal", []string{"--"}},
	{"konsole", []string{"-e"}},
}

// TerminalCmd opens a terminal that shows text and then is the person's own
// shell. The text is printed and never run. ok is false when there is no
// terminal.
func TerminalCmd(look func(string) (string, error), text string) (cmd *exec.Cmd, ok bool) {
	for _, t := range terminals {
		bin, err := look(t.name)
		if err != nil {
			continue
		}
		args := append(append([]string{}, t.args...), "/bin/sh", "-c", `printf '%s\n\n' "$1"; exec "${SHELL:-/bin/sh}"`, "visor", text)
		return exec.Command(bin, args...), true
	}
	return nil, false
}
