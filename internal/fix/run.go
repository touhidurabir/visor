package fix

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/touhidurabir/visor/internal/procs"
)

func itoa(n int) string { return strconv.Itoa(n) }

// Cmd is a command that runs as this user. No Timeout: as long as it takes.
type Cmd struct {
	Path      string
	Args, Env []string
	Timeout   time.Duration
}

// Progress is what a running fix says: which step, how it goes ("run",
// "done" or "failed"), and its newest output. "end" is the last one, after
// the checks have run again.
type Progress struct {
	Fix    ID
	Step   int
	State  string
	Output string
}

// Result is how a run ended. Err is nil when every step worked, which
// isn't yet success: the checks decide that.
type Result struct {
	Step   string // the title of the step that failed
	Err    error
	Output string // the end of everything the steps printed
}

// ErrAlive means a supervisord with this config runs already.
var ErrAlive = errors.New("a supervisord with this config is already running")

const (
	keepOutput = 64 << 10               // the output kept for the explanation
	keepLines  = 200                    // the most lines one event carries
	emitEvery  = 100 * time.Millisecond // at most this many events
	// pipeWait is how long a command's leftover children may hold its
	// output open: supervisord's do, when it becomes a daemon.
	pipeWait = 3 * time.Second
)

// runner is what an action works with.
type runner struct {
	path []string // the login shell's PATH
	out  *output
}

type action interface {
	run(ctx context.Context, r *runner) error
}

// Run runs p's steps in order and stops at the first that fails. path is
// the PATH its commands get: the login shell's, so programs supervisord
// starts find Homebrew's tools.
func Run(ctx context.Context, p Plan, path []string, emit func(Progress)) Result {
	out := &output{}
	for i, a := range p.do {
		step := i
		out.begin(func(text string) { emit(Progress{Fix: p.ID, Step: step, State: "run", Output: text}) })
		emit(Progress{Fix: p.ID, Step: i, State: "run"})
		err := a.run(ctx, &runner{path: path, out: out})
		if err == nil {
			err = ctx.Err()
		}
		out.flush()
		if err != nil {
			emit(Progress{Fix: p.ID, Step: i, State: "failed"})
			return Result{Step: p.Steps[i].Title, Err: err, Output: out.kept()}
		}
		emit(Progress{Fix: p.ID, Step: i, State: "done"})
	}
	return Result{Output: out.kept()}
}

// output keeps the end of what the steps print and passes new lines on, a
// few times a second at most: a build prints thousands of them.
type output struct {
	mu   sync.Mutex
	all  []byte
	line []byte
	new  []string
	emit func(string)
	last time.Time
}

func (o *output) begin(emit func(string)) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.emit = emit
}

func (o *output) Write(b []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.all = append(o.all, b...); len(o.all) > 2*keepOutput {
		o.all = append([]byte(nil), o.all[len(o.all)-keepOutput:]...)
	}
	for _, c := range b {
		switch {
		case c == '\n' || c == '\r':
			o.endLine()
		case len(o.line) < 4096:
			o.line = append(o.line, c)
		}
	}
	if time.Since(o.last) >= emitEvery {
		o.send()
	}
	return len(b), nil
}

func (o *output) endLine() {
	if len(o.line) == 0 {
		return
	}
	if o.new = append(o.new, string(bytes.ToValidUTF8(o.line, []byte("?")))); len(o.new) > 2*keepLines {
		o.new = append([]string(nil), o.new[len(o.new)-keepLines:]...)
	}
	o.line = o.line[:0]
}

func (o *output) send() {
	if len(o.new) == 0 || o.emit == nil {
		return
	}
	lines := o.new
	if len(lines) > keepLines {
		lines = lines[len(lines)-keepLines:]
	}
	o.emit(hideSecrets(strings.Join(lines, "\n")))
	o.new, o.last = nil, time.Now()
}

func (o *output) flush() {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.endLine()
	o.send()
}

func (o *output) kept() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	all := o.all
	if len(all) > keepOutput {
		all = all[len(all)-keepOutput:]
	}
	return strings.TrimSpace(string(bytes.ToValidUTF8(all, []byte("?"))))
}

// command runs one command as this user.
type command struct{ Cmd }

func (c command) run(ctx context.Context, r *runner) error {
	if c.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, c.Timeout)
		defer cancel()
	}
	cmd := exec.CommandContext(ctx, c.Path, c.Args...)
	cmd.Dir = os.TempDir()
	cmd.Env = os.Environ()
	if len(r.path) > 0 {
		cmd.Env = append(cmd.Env, "PATH="+strings.Join(r.path, string(os.PathListSeparator)))
	}
	cmd.Env = append(cmd.Env, c.Env...)
	cmd.Stdout, cmd.Stderr = r.out, r.out
	// Its own process group, so Cancel reaches what it started too.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
	cmd.WaitDelay = pipeWait
	err := cmd.Run()
	if errors.Is(err, exec.ErrWaitDelay) && ctx.Err() == nil {
		return nil // the command ended; only a daemon's pipes were still open
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

// makeDir creates the folder programs go in.
type makeDir struct{ Path string }

func (m makeDir) run(context.Context, *runner) error { return os.MkdirAll(m.Path, 0o755) }

// moveAside renames files this user can't write but whose folder is theirs,
// so supervisord makes new ones.
type moveAside struct{ Paths []string }

func (m moveAside) run(_ context.Context, r *runner) error {
	for _, p := range m.Paths {
		to := asideName(p)
		if err := os.Rename(p, to); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return err
		}
		_, _ = fmt.Fprintf(r.out, "%s is now %s\n", p, filepath.Base(to))
	}
	return nil
}

// asideName is the name a file or folder of root's gets when it makes room.
func asideName(p string) string {
	base := p + ".root-" + time.Now().Format("2006-01-02")
	name := base
	for i := 2; ; i++ {
		if _, err := os.Lstat(name); errors.Is(err, os.ErrNotExist) {
			return name
		}
		name = base + "-" + itoa(i)
	}
}

// stopOwn asks this user's own supervisord to end and waits until it has
// stopped its programs, however long they take.
type stopOwn struct {
	PID     int
	Started string
}

func (s stopOwn) run(ctx context.Context, r *runner) error {
	same := func() bool {
		now, err := procs.StartTime(ctx, s.PID)
		return err == nil && now == s.Started
	}
	if !same() {
		return ctx.Err() // it ended by itself
	}
	if err := syscall.Kill(s.PID, syscall.SIGTERM); err != nil && !errors.Is(err, syscall.ESRCH) {
		return err
	}
	said := false
	for begin := time.Now(); same(); {
		if !said && time.Since(begin) > 3*time.Second {
			said = true
			_, _ = fmt.Fprintln(r.out, "Waiting for your programs to stop…")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
	return ctx.Err()
}

// startOnce starts supervisord, unless one runs with this config already.
// Wait is how long launchd gets to start it by itself first.
type startOnce struct {
	Conf string
	Cmd  Cmd
	Wait time.Duration
}

func (s startOnce) run(ctx context.Context, r *runner) error {
	for deadline := time.Now().Add(s.Wait); ; {
		ps, err := procs.List(ctx)
		if err != nil {
			return err
		}
		if alive := procs.Using(ps, s.Conf, procs.Cwd); len(alive) > 0 {
			if s.Wait > 0 && alive[0].UID == os.Getuid() {
				return nil // launchd was quicker
			}
			return ErrAlive
		}
		if !time.Now().Before(deadline) {
			return command{s.Cmd}.run(ctx, r)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
}
