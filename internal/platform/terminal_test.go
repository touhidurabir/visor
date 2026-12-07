package platform

import (
	"errors"
	"os/exec"
	"strings"
	"testing"
)

func TestTerminalCmd(t *testing.T) {
	has := func(names ...string) func(string) (string, error) {
		return func(n string) (string, error) {
			for _, h := range names {
				if h == n {
					return "/usr/bin/" + n, nil
				}
			}
			return "", errors.New("not found")
		}
	}
	for _, c := range []struct {
		there []string
		want  string
	}{
		{[]string{"konsole", "x-terminal-emulator", "xdg-terminal-exec"}, "/usr/bin/xdg-terminal-exec /bin/sh"},
		{[]string{"konsole", "gnome-terminal", "x-terminal-emulator"}, "/usr/bin/x-terminal-emulator -e /bin/sh"},
		{[]string{"konsole", "gnome-terminal"}, "/usr/bin/gnome-terminal -- /bin/sh"},
		{[]string{"konsole"}, "/usr/bin/konsole -e /bin/sh"},
	} {
		cmd, ok := TerminalCmd(has(c.there...), "x")
		if got := strings.Join(cmd.Args, " "); !ok || !strings.HasPrefix(got, c.want) {
			t.Errorf("%v: %s", c.there, got)
		}
	}
	if _, ok := TerminalCmd(has(), "x"); ok {
		t.Error("a terminal out of nothing")
	}
	// What it shows is shown, not run.
	cmd, _ := TerminalCmd(has("konsole"), "sudo rm -rf / $(touch x) `id` 'q'")
	sh := exec.Command(cmd.Args[2], cmd.Args[3:]...)
	sh.Env = []string{"SHELL=/usr/bin/true"}
	if out, err := sh.Output(); err != nil || string(out) != "sudo rm -rf / $(touch x) `id` 'q'\n\n" {
		t.Errorf("%v %q", err, out)
	}
}
