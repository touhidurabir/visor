package admin

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"strings"
)

// System asks with macOS's own password window.
func System() Runner { return osascript{} }

type osascript struct{}

// appleScript runs the shell script in its second argument with the rest as
// its values. `quoted form of` keeps every one of them a single word. The
// shell starts with nothing but a fixed PATH in its environment.
func appleScript(elevate string) []string {
	return []string{
		"on run argv",
		`set cmd to "/usr/bin/env -i PATH=/usr/bin:/bin:/usr/sbin:/sbin /bin/sh -c " & quoted form of (item 2 of argv) & " visor"`,
		"repeat with i from 3 to (count of argv)",
		`set cmd to cmd & " " & quoted form of (item i of argv)`,
		"end repeat",
		"do shell script cmd" + elevate + " without altering line endings",
		"end run",
	}
}

const asAdministrator = " with prompt (item 1 of argv) with administrator privileges"

func osaArgs(elevate string, o Op) []string {
	var args []string
	for _, l := range appleScript(elevate) {
		args = append(args, "-e", l)
	}
	return append(append(args, "--", o.prompt, wrap(o.body)), o.args...)
}

func (osascript) Run(ctx context.Context, o Op, _ func(string)) (Result, error) {
	if len(o.files) > 0 {
		return Result{}, ErrNoWindow // contents would be in the arguments: no such operation exists on a Mac
	}
	// Not tied to ctx: killing osascript would leave root's script running
	// with nobody to say how it ended.
	_ = ctx
	var out, errOut bytes.Buffer
	cmd := exec.Command("/usr/bin/osascript", osaArgs(asAdministrator, o)...)
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err := cmd.Run()
	return osaResult(out.String(), errOut.String(), err)
}

// osaResult tells the script's own end from macOS's: a closed window (-128,
// or -60006 from Authorization.h), a refused password or no administrator
// (-60005, -60007).
func osaResult(out, errOut string, err error) (Result, error) {
	if r, ok := result(out); ok {
		return r, nil
	}
	switch {
	case strings.Contains(errOut, "(-128)") || strings.Contains(errOut, "(-60006)"):
		return Result{}, ErrDismissed
	case strings.Contains(errOut, "(-6000"):
		return Result{}, ErrNotAllowed
	}
	text := strings.TrimSpace(out + "\n" + errOut)
	if err != nil {
		return Result{Output: text}, errors.Join(ErrBrokenOff, err)
	}
	return Result{Output: text}, ErrBrokenOff
}

// CanAsk reports whether configs can be saved as the administrator: only on
// Linux. On a Mac Visor's root scripts write no files.
func CanAsk() bool { return false }
