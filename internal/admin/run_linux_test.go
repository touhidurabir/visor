package admin

import (
	"errors"
	"strings"
	"testing"
)

func TestPkexecArgs(t *testing.T) {
	if got := strings.Join(pkexecArgs, " "); got != "/usr/bin/pkexec --disable-internal-agent /bin/sh" {
		t.Error(got)
	}
}

// Recorded on Ubuntu 24.04 on 2026-12-07.
func TestPkexecResult(t *testing.T) {
	for _, c := range []struct {
		out, errOut string
		exit        int
		want        error
		code        int
	}{
		{"x\n\nVISOR-EXIT:127\n", "", 0, nil, 127},
		{"", "Error executing command as another user: Request dismissed\n", 126, ErrDismissed, 0},
		{"", "Error executing command as another user: No authentication agent found.\n", 127, ErrNoWindow, 0},
		{"", "Error executing command as another user: Not authorized\n\nThis incident has been reported.\n", 127, ErrNotAllowed, 0},
		{"half", "", -1, ErrBrokenOff, 0},
		{"", "", 1, ErrBrokenOff, 0},
	} {
		if r, err := pkexecResult(c.out, c.errOut, c.exit); !errors.Is(err, c.want) || r.Code != c.code {
			t.Errorf("%q %d = %+v, %v", c.errOut, c.exit, r, err)
		}
	}
}

func TestLinesComeOneByOne(t *testing.T) {
	var got []string
	l := &lines{each: func(s string) { got = append(got, s) }}
	for _, s := range []string{"one\ntw", "o\n", "VISOR-OLD:abc\n\n", "VISOR-EXIT:0\n"} {
		_, _ = l.Write([]byte(s))
	}
	if strings.Join(got, "|") != "one|two|VISOR-OLD:abc" || !strings.Contains(l.String(), "VISOR-OLD:abc") {
		t.Errorf("%v", got)
	}
}
