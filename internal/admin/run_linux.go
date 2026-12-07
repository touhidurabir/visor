package admin

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"strings"
	"sync"
)

// System asks with the desktop's own password window, through polkit.
func System() Runner { return pkexec{} }

// CanAsk reports whether there is a pkexec. Whether the desktop has a
// window for it shows only when it is asked.
func CanAsk() bool {
	_, err := exec.LookPath(pkexecArgs[0])
	return err == nil
}

type pkexec struct{}

// pkexecArgs: the script comes on standard input, because polkit's window
// shows the whole command line. Without the internal agent, pkexec never
// asks on a terminal nobody sees.
var pkexecArgs = []string{"/usr/bin/pkexec", "--disable-internal-agent", "/bin/sh"}

func (pkexec) Run(ctx context.Context, o Op, line func(string)) (Result, error) {
	// Not tied to ctx: an install that is killed halfway breaks other
	// software, and pkexec's child is root's anyway.
	_ = ctx
	out := &lines{each: line}
	var errOut bytes.Buffer
	cmd := exec.Command(pkexecArgs[0], pkexecArgs[1:]...)
	cmd.Stdin = bytes.NewReader(frame(o))
	cmd.Stdout, cmd.Stderr = out, &errOut
	err := cmd.Run()
	if errors.Is(err, exec.ErrNotFound) || errors.Is(err, exec.ErrDot) {
		return Result{}, ErrNoWindow
	}
	code := -1
	if cmd.ProcessState != nil {
		code = cmd.ProcessState.ExitCode()
	}
	return pkexecResult(out.String(), errOut.String(), code)
}

// pkexecResult tells the script's end from pkexec's own: 126 when the
// window was closed, 127 when the user may not, or when there is no agent
// to show a window.
func pkexecResult(out, errOut string, code int) (Result, error) {
	if r, ok := result(out); ok {
		return r, nil
	}
	text := strings.TrimSpace(out + "\n" + errOut)
	switch {
	case code == 126:
		return Result{}, ErrDismissed
	case code == 127 && strings.Contains(errOut, "No authentication agent"):
		return Result{}, ErrNoWindow
	case code == 127:
		return Result{Output: text}, ErrNotAllowed
	case code == -1 && text == "":
		return Result{}, ErrNoWindow // pkexec isn't installed
	}
	return Result{Output: text}, ErrBrokenOff
}

// lines passes each whole line on as it comes, but not how it ended.
type lines struct {
	mu   sync.Mutex
	all  bytes.Buffer
	part []byte
	each func(string)
}

func (l *lines) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.all.Len() < 16<<20 {
		l.all.Write(b)
	}
	l.part = append(l.part, b...)
	for {
		i := bytes.IndexByte(l.part, '\n')
		if i < 0 {
			return len(b), nil
		}
		s := string(l.part[:i])
		l.part = l.part[i+1:]
		if l.each != nil && s != "" && !strings.HasPrefix(s, exitMark) {
			l.each(s)
		}
	}
}

func (l *lines) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.all.String()
}
