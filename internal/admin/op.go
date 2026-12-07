// Package admin is the only place that can make something run as the
// administrator. An Op is one of a few fixed shell scripts with checked
// values; System runs it after the system itself has asked for a password
// (osascript on macOS, pkexec on Linux). Visor never sees that password.
//
// The rules every script keeps:
//   - It runs only the system's own programs, with a fixed PATH.
//   - It changes nothing below a folder somebody other than root can write,
//     and follows no symlink.
//   - Its values are arguments, never pasted into the script, and none of
//     them is a secret: other users can see arguments with ps.
package admin

import (
	"context"
	"errors"
	"strconv"
	"strings"
)

// Op is something to do as the administrator. Only this package makes one.
type Op struct {
	name, prompt, shown string
	body                string // the body of the script's main function
	args                []string
	files               [][]byte // contents the script gets as $file0, $file1, … (Linux only)
}

// Name names the operation ("takeover").
func (o Op) Name() string { return o.name }

// Prompt is what macOS's password window says.
func (o Op) Prompt() string { return o.prompt }

// Shown is the operation as commands a person could type.
func (o Op) Shown() string { return o.shown }

// String is everything the operation does, for a plan's key.
func (o Op) String() string {
	var b strings.Builder
	b.WriteString(strings.Join(append([]string{o.name, o.body}, o.args...), "\x00"))
	for _, f := range o.files {
		b.WriteString("\x00")
		b.Write(f)
	}
	return b.String()
}

// Result is how a script ended: its code and what it printed.
type Result struct {
	Code   int
	Output string
}

// Runner asks for the administrator and runs an operation. line gets the
// output as it comes, where the system passes it on (Linux).
type Runner interface {
	Run(ctx context.Context, o Op, line func(string)) (Result, error)
}

var (
	// ErrDismissed: the password window was closed. Nothing ran.
	ErrDismissed = errors.New("the password window was closed")
	// ErrNotAllowed: the password was refused, or the user may not do this.
	ErrNotAllowed = errors.New("the system didn't allow it")
	// ErrNoWindow: this computer has no password window to ask with.
	ErrNoWindow = errors.New("there is no password window to ask with")
	// ErrBrokenOff: it started, but how it ended isn't known.
	ErrBrokenOff = errors.New("it stopped before it was done")
	// ErrUnsafePath: a folder in the path isn't root's alone.
	ErrUnsafePath = errors.New("the administrator must not change this path")
	// ErrValue: a value that no operation accepts.
	ErrValue = errors.New("not a value the administrator's script accepts")
)

// Codes the scripts end with.
const (
	CodeUnsafe  = 22 // a path isn't root's alone
	CodeChanged = 20 // a file isn't what it was when the person looked
	CodeExists  = 23 // a file is already there
	CodeOther   = 24 // the process isn't the one that was shown
	CodeLeft    = 25 // a program is still running
	CodeSocket  = 26 // the socket isn't supervisord's
	CodeGone    = 27 // supervisord didn't end, or didn't come back
	CodeSlow    = 28 // supervisord is still stopping its programs
	CodeRefused = 29 // supervisord didn't take the restart and runs on
)

// exitMark ends a script's output. Without it, the system ended the script
// or never started it.
const exitMark = "VISOR-EXIT:"

// wrap is the whole script: the shared functions, main, and the line with
// its code. main gets no input, so no command can read what follows it.
func wrap(body string) string {
	return "exec 2>&1\numask 077\n" + functions + "main() {\n" + body + "\n}\n( main \"$@\" ) </dev/null\nprintf '\\n" + exitMark + "%d\\n' \"$?\"\nexit 0\n"
}

// result reads a script's output. ok is false without the last line.
func result(out string) (r Result, ok bool) {
	i := strings.LastIndex(out, exitMark)
	if i < 0 || (i > 0 && out[i-1] != '\n') {
		return Result{Output: strings.TrimSpace(out)}, false
	}
	code, err := strconv.Atoi(strings.TrimSpace(out[i+len(exitMark):]))
	if err != nil {
		return Result{Output: strings.TrimSpace(out)}, false
	}
	return Result{Code: code, Output: strings.TrimSpace(out[:i])}, true
}

// plain reports whether s can be a value: no control characters, which
// would hide what a person is shown.
func plain(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}
