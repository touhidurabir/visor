package admin

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Through osascript, without the administrator: every value arrives as it
// is, the environment is empty, and nothing in a value runs.
func TestValuesStayValues(t *testing.T) {
	dir := t.TempDir()
	o := Op{prompt: "x", body: `for a in "$@"; do printf '[%s]\n' "$a"; done
echo "$HOME$PATH"
return 25`, args: nasty}
	cmd := exec.Command("/usr/bin/osascript", osaArgs("", o)...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	r, rerr := osaResult(string(out), "", nil)
	want := "[" + strings.Join(nasty, "]\n[") + "]\n/usr/bin:/bin:/usr/sbin:/sbin"
	if rerr != nil || r.Code != 25 || r.Output != want {
		t.Errorf("%v, code %d\ngot  %q\nwant %q", rerr, r.Code, r.Output, want)
	}
	if _, err := os.Stat(filepath.Join(dir, "x")); err == nil {
		t.Error("a value ran")
	}
}

// Apple's numbers: -128 is userCanceledErr, -60005 and -60006 are
// errAuthorizationDenied and errAuthorizationCanceled. Real windows are
// checked by hand (docs/testing.md).
func TestDarwinResult(t *testing.T) {
	exit1 := errors.New("exit status 1")
	for _, c := range []struct {
		out, errOut string
		err         error
		want        error
		code        int
	}{
		{"x\n\nVISOR-EXIT:26\n", "", nil, nil, 26},
		{"", "0:1: execution error: User canceled. (-128)", exit1, ErrDismissed, 0},
		{"", "0:1: execution error: The administrator user name or password was incorrect. (-60007)", exit1, ErrNotAllowed, 0},
		{"", "0:1: execution error: The administrator user name or password was incorrect. (-60005)", exit1, ErrNotAllowed, 0},
		{"", "0:1: execution error: x (-60006)", exit1, ErrDismissed, 0},
		{"half", "execution error: something", exit1, ErrBrokenOff, 0},
		{"half", "", nil, ErrBrokenOff, 0},
	} {
		r, err := osaResult(c.out, c.errOut, c.err)
		if !errors.Is(err, c.want) || r.Code != c.code {
			t.Errorf("%q %q = %+v, %v", c.out, c.errOut, r, err)
		}
	}
}

func TestNoContentsInArguments(t *testing.T) {
	if _, err := (osascript{}).Run(t.Context(), Op{files: [][]byte{[]byte("x")}}, nil); !errors.Is(err, ErrNoWindow) {
		t.Error(err)
	}
}
