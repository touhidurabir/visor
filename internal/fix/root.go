package fix

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/touhidurabir/visor/internal/admin"
	"github.com/touhidurabir/visor/internal/apply"
	"github.com/touhidurabir/visor/internal/config"
	"github.com/touhidurabir/visor/internal/platform"
	"github.com/touhidurabir/visor/internal/procs"
	"github.com/touhidurabir/visor/internal/supervisor"
)

// RootFacts are what the fixes for a supervisord of root's on a Mac depend
// on.
type RootFacts struct {
	D           config.Discovery
	Inv         config.Inventory
	Content     []byte // supervisord.conf
	Supervisord string // the person's own supervisord
	Brews       []Brew
	User        string
	UID         int

	Alive   []procs.Supervisord
	Started string // when Alive[0] started
	Label   string // the launchd job that runs it, "" when none does
	// LabelUnknown: launchd couldn't be asked, so it may have a job.
	LabelUnknown bool
	Check        string   // what supervisord's parser says is wrong
	Unchecked    string   // why the parser couldn't be asked, "" when it was
	Work         string   // the folder the person's own supervisord would run in
	Env          []string // the environment the check gets

	// Root is whose supervisord it is: 0, or the tester's in tests.
	Root int
}

// Refusal says why a fix isn't offered, in a sentence for the person.
type Refusal string

// daemonConf are the settings of [supervisord] and [unix_http_server] that
// decide whether this user could run it.
type daemonConf struct {
	user, chown, childLogDir string
	password                 bool
}

func readDaemonConf(content []byte, conf string) daemonConf {
	var c daemonConf
	f, err := config.ParseINI(bytes.NewReader(content), conf)
	if err != nil {
		return c
	}
	here := map[string]string{"here": filepath.Dir(conf)}
	get := func(section, key string) string {
		s, _ := f.Section(section)
		v, _ := s.Get(key)
		return config.Expand(strings.TrimSpace(v), here)
	}
	c.user, c.chown, c.childLogDir = get("supervisord", "user"), get("unix_http_server", "chown"), get("supervisord", "childlogdir")
	c.password = get("unix_http_server", "username") != ""
	return c
}

// target is root's supervisord, or why Visor can't tell which one it is.
func (f RootFacts) target() (admin.Target, Refusal) {
	sock, ok := f.D.Transport.(supervisor.UnixTransport)
	switch {
	case len(f.Alive) == 0:
		return admin.Target{}, "Visor can’t find the process of the supervisord that has this socket."
	case slices.ContainsFunc(f.Alive, func(s procs.Supervisord) bool { return s.Guess }):
		return admin.Target{}, "A supervisord was started with the bare name of its config, so Visor can’t tell whether it is this one."
	case len(f.Alive) > 1:
		return admin.Target{}, "More than one supervisord runs with this config. Stop the one you don’t need first."
	case f.Alive[0].UID != f.Root:
		return admin.Target{}, Refusal("This supervisord belongs to " + UserName(f.Alive[0].UID) + ", not to the administrator.")
	case !ok || f.Started == "":
		return admin.Target{}, "Visor can’t reach this supervisord’s socket."
	case f.LabelUnknown:
		return admin.Target{}, "Visor can’t tell whether macOS runs this supervisord as a service, which would bring it back."
	case f.Check == "" && f.Unchecked != "":
		return admin.Target{}, Refusal("Visor can’t tell whether supervisord would start again, so it doesn’t stop it: " + f.Unchecked + ".")
	case readDaemonConf(f.Content, f.D.ConfigPath).password:
		return admin.Target{}, "This supervisord asks for a username and password, which Visor never gives to the administrator’s commands."
	}
	return admin.Target{PID: f.Alive[0].PID, Started: f.Started, Socket: sock.Path, Label: f.Label, StopWait: StopTime(f.Inv)}, ""
}

// StopTime is how long supervisord may take to stop everything. It stops
// one group after the other, and waits for each program's stopwaitsecs
// before it ends it itself.
func StopTime(inv config.Inventory) time.Duration {
	groups := map[string]int{}
	for _, f := range inv.Files {
		for _, p := range f.Programs {
			secs := 10
			v, _ := p.Section.Get("stopwaitsecs")
			if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n >= 0 {
				secs = min(n, 24*60*60)
			}
			groups[p.Group] = max(groups[p.Group], secs)
		}
	}
	all := 10
	for _, secs := range groups {
		all += secs
	}
	return time.Duration(min(all, 24*60*60)) * time.Second
}

// processes is how many processes the programs are.
func processes(inv config.Inventory) int {
	n := 0
	for _, f := range inv.Files {
		for _, p := range f.Programs {
			n += p.NumProcs
		}
	}
	return n
}

func yourPrograms(n int) string {
	if n == 1 {
		return "Your program"
	}
	return "Your " + itoa(n) + " programs"
}

var lowPort = regexp.MustCompile(`(?:--?port[= ]|-p[= ]?|:)(\d{1,5})(?:\D|$)`)

// LostPrograms are the programs only the administrator's supervisord can
// run, because they run as somebody else.
func LostPrograms(inv config.Inventory, user string, uid int) []string {
	var out []string
	for _, f := range inv.Files {
		for _, p := range f.Programs {
			if u, _ := p.Section.Get("user"); strings.TrimSpace(u) != "" && strings.TrimSpace(u) != user && strings.TrimSpace(u) != itoa(uid) {
				out = append(out, p.Name)
			}
		}
	}
	return out
}

// cost is what stops working once this user runs the programs.
func (f RootFacts) cost() []string {
	var out []string
	if n := processes(f.Inv); n > 0 {
		w := yourPrograms(n) + " stop for a moment."
		if n == 1 {
			w = "Your program stops for a moment."
		}
		out = append(out, w)
	}
	lost := LostPrograms(f.Inv, f.User, f.UID)
	for _, name := range lost {
		out = append(out, "“"+name+"” runs as another user, so it won’t start afterwards.")
	}
	for _, file := range f.Inv.Files {
		for _, p := range file.Programs {
			cmd, _ := p.Section.Get("command")
			if m := lowPort.FindStringSubmatch(cmd); m != nil && !slices.Contains(lost, p.Name) {
				if n, _ := strconv.Atoi(m[1]); n > 0 && n < 1024 {
					out = append(out, "“"+p.Name+"” uses port "+m[1]+", which may need the administrator.")
				}
			}
		}
	}
	return out
}

// slowPrograms names the programs that may take more than 30 seconds to stop.
func slowPrograms(inv config.Inventory) string {
	var names []string
	for _, f := range inv.Files {
		for _, p := range f.Programs {
			v, _ := p.Section.Get("stopwaitsecs")
			if n, _ := strconv.Atoi(strings.TrimSpace(v)); n > 30 {
				names = append(names, "“"+p.Name+"”")
			}
		}
	}
	if len(names) == 0 {
		return ""
	}
	return strings.Join(names, ", ") + " can take long to stop, and Visor waits for that."
}

// PlanTakeover is "Run it as me": stop root's supervisord and start the
// person's own with the same config. Refusal says why it isn't offered.
func PlanTakeover(f RootFacts) (Plan, Refusal) {
	t, no := f.target()
	if no != "" {
		return Plan{}, no
	}
	c := readDaemonConf(f.Content, f.D.ConfigPath)
	owner, _, _ := strings.Cut(c.chown, ":")
	me := func(u string) bool { return u == "" || u == f.User || u == itoa(f.UID) }
	switch {
	case f.Label != "" && !admin.BrewJob(f.Label):
		return Plan{}, Refusal("It is run by “" + f.Label + "”, which somebody set up on this Mac on purpose, so Visor leaves it alone.")
	case f.Supervisord == "":
		return Plan{}, "supervisord isn’t installed for you, so nothing could take its place."
	case f.Check != "":
		return Plan{}, "supervisord couldn’t start again: one of the configs has a mistake. Fix that first."
	case f.D.NoDaemon:
		return Plan{}, "This config keeps supervisord in the foreground (nodaemon=true), so Visor can’t start it for you."
	case !me(c.user):
		return Plan{}, Refusal("supervisord.conf says it runs as “" + c.user + "” (user=), which only the administrator can do. Remove that line first.")
	case !me(owner):
		return Plan{}, Refusal("supervisord.conf gives the socket to “" + owner + "” (chown=), which only the administrator can do. Remove that line first.")
	}
	for _, file := range []string{f.D.LogFile, f.D.PidFile, t.Socket} {
		if file != "" && !platform.DirWritable(filepath.Dir(file)) {
			return Plan{}, Refusal("supervisord writes to " + filepath.Dir(file) + ", which isn’t yours. Change that path in supervisord.conf first.")
		}
	}
	if c.childLogDir != "" && filepath.IsAbs(c.childLogDir) && !platform.DirWritable(c.childLogDir) {
		return Plan{}, Refusal("supervisord writes to " + c.childLogDir + ", which isn’t yours. Change childlogdir in supervisord.conf first.")
	}
	op, err := admin.TakeOver(t)
	if err != nil {
		return Plan{}, Refusal("Visor can’t do this here: " + err.Error())
	}
	shown, brew := StartCommand(f.D, f.Supervisord, f.Brews)
	start := startOnce{Conf: f.D.ConfigPath, Cmd: Cmd{Path: f.Supervisord, Args: []string{"-c", f.D.ConfigPath}, Timeout: startTimeout, Dir: f.Work}}
	if brew != nil {
		start.Cmd = brewServices(*brew, "start")
	}
	p := Plan{ID: Takeover, Title: "Run supervisord as yourself", Button: "Run it as me", Badge: "Recommended",
		Meta: "macOS asks for an administrator’s password once. Visor never sees it."}
	if w := strings.Join(f.cost(), " "); w != "" {
		p.Warnings = append(p.Warnings, w)
	}
	if w := slowPrograms(f.Inv); w != "" {
		p.Warnings = append(p.Warnings, w)
	}
	p.add(Step{Title: "Stop the copy that runs as the administrator", Detail: "And stop it coming back when the Mac restarts", Admin: true}, asAdmin{Op: op, Watch: t.PID})
	p.add(Step{Title: "Check that it’s really gone", Detail: "So nothing runs twice"}, gone{})
	p.add(Step{Title: "Start it again as you", Detail: "Old log files are kept, under a new name"}, sequence{asideNow{f.D.ConfigPath}, start})
	p.Commands = "# as the administrator\n" + op.Shown() + "\n# as you\n" + shown
	return p.seal(), ""
}

// PlanOpenSocket is "Keep it as the administrator": one line in
// supervisord.conf gives the socket to this user, and root's supervisord
// reads it again. Only where launchd would start it again if that failed.
func PlanOpenSocket(f RootFacts) (Plan, Refusal) {
	t, no := f.target()
	if no != "" {
		return Plan{}, no
	}
	conf := f.D.ConfigPath
	switch {
	case f.Label == "":
		return Plan{}, "It was started by hand, so nothing would start it again if the change didn’t work."
	case f.Check != "":
		return Plan{}, "supervisord couldn’t start again: one of the configs has a mistake. Fix that first."
	case !platform.DirWritable(filepath.Dir(conf)) || apply.CheckWritable(conf) != nil:
		return Plan{}, Refusal(conf + " isn’t yours to change.")
	}
	next, err := config.OpenSocket(f.Content, f.UID, f.User)
	if errors.Is(err, config.ErrSocketShared) {
		return Plan{}, "supervisord.conf already opens the socket to others. Visor doesn’t change that."
	}
	if err != nil {
		return Plan{}, Refusal("Visor can’t change supervisord.conf: " + err.Error() + ".")
	}
	op, err := admin.Restart(t)
	if err != nil {
		return Plan{}, Refusal("Visor can’t do this here: " + err.Error())
	}
	restart := "Your programs restart too"
	if n := processes(f.Inv); n > 0 {
		restart = yourPrograms(n) + " restart too"
		if n == 1 {
			restart = "Your program restarts too"
		}
	}
	p := Plan{ID: OpenSocket, Title: "Change supervisord.conf", Button: "Change it and restart",
		Meta:     "macOS asks for an administrator’s password once. Visor never sees it.",
		Warnings: []string{"supervisord keeps running as the administrator. Any program you run could then use it to act as the administrator. Running supervisord as yourself is safer."},
		File:     conf, Before: string(f.Content), After: string(next)}
	if w := slowPrograms(f.Inv); w != "" {
		p.Warnings = append(p.Warnings, w)
	}
	p.add(Step{Title: "Check the change", Detail: "With supervisord’s own config check"}, checkChange{Supervisord: f.Supervisord, Conf: conf, Next: string(next), Work: f.Work, Env: f.Env})
	p.add(Step{Title: "Save it", Detail: "The file as it is now is kept, and put back if supervisord doesn’t start with the change"},
		writeConf{Conf: conf, Before: string(f.Content), After: string(next)})
	p.add(Step{Title: "Restart supervisord", Detail: restart, Admin: true}, asAdmin{Op: op})
	p.Commands = "# add under [unix_http_server] in " + oneLine(conf) + "\n" + addedLine(f.Content, next) + "\n" + op.Shown()
	return p.seal(), ""
}

// oneLine keeps a path inside a comment of a command people paste.
func oneLine(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return '?'
		}
		return r
	}, s)
}

// addedLine is the line next has that before hasn't.
func addedLine(before, next []byte) string {
	old := strings.Split(string(before), "\n")
	for _, l := range strings.Split(string(next), "\n") {
		if !slices.Contains(old, l) {
			return strings.TrimRight(l, "\r")
		}
	}
	return ""
}

// PlanUndoConf puts supervisord.conf back as it was before OpenSocket.
// Visor is let in by now, so it asks supervisord to restart itself, without
// a password. Afterwards the socket is root's again.
func PlanUndoConf(conf, before, after string, t supervisor.Transport, supervisord, work string, env ...string) Plan {
	p := Plan{ID: UndoConf, Title: "Put supervisord.conf back", Button: "Put it back",
		Meta: "No password needed. Visor can’t reach supervisord afterwards.", Warnings: []string{"Your programs restart."},
		File: conf, Before: after, After: before}
	p.add(Step{Title: "Check the old file", Detail: "With supervisord’s own config check"}, checkChange{Supervisord: supervisord, Conf: conf, Next: before, Work: work, Env: env})
	p.add(Step{Title: "Put the old file back"}, writeConf{Conf: conf, Before: after, After: before})
	p.add(Step{Title: "Restart supervisord"}, restartSelf{URL: t.URL(), transport: t})
	p.Commands = "# take the chown= line out of " + oneLine(conf) + " again\nsupervisorctl -c " + shellQuote(conf) + " reload"
	return p.seal()
}

// PlanOwnFolder makes a config folder that isn't this user's theirs, with
// no password: whoever owns the folder above may swap it for a copy. Only
// for a supervisord that runs as this user, because one that runs as root
// would run whatever this user puts there.
func PlanOwnFolder(dir string, files int) Plan {
	p := Plan{ID: OwnFolder, Title: "Make the folder yours", Button: "Make it mine", Meta: "No password needed.",
		Commands: fmt.Sprintf("cp -Rp %[1]s %[1]s.mine\nmv %[1]s %[2]s\nmv %[1]s.mine %[1]s", shellQuote(dir), shellQuote(asideName(dir)))}
	what := "The folder and everything in it"
	if files > 0 {
		what = fmt.Sprintf("%s, with %d %s", dir, files, map[bool]string{true: "config", false: "configs"}[files == 1])
	}
	p.add(Step{Title: "Copy the folder", Detail: what}, ownFolder{dir})
	p.add(Step{Title: "Use the copy", Detail: "The old folder is kept, under a new name"}, useCopy{dir})
	return p.seal()
}

// asAdmin asks for the administrator and runs one operation.
type asAdmin struct {
	Op admin.Op
	// Watch is the process to look for afterwards, with all below it.
	Watch int
	// Conf is the config a script that changes one tells us about.
	Conf string
}

// String makes the operation part of the plan's key.
func (a asAdmin) String() string { return fmt.Sprintf("%d %s %s", a.Watch, a.Conf, a.Op) }

// AdminError is an administrator's script that ended with a code.
type AdminError struct {
	Op   string
	Code int
}

func (e AdminError) Error() string {
	return "the administrator’s step “" + e.Op + "” ended with code " + itoa(e.Code)
}

func (a asAdmin) run(ctx context.Context, r *runner) error {
	if r.Admin == nil {
		return admin.ErrNoWindow
	}
	if a.Watch != 0 {
		ps, err := procs.List(ctx)
		if err != nil {
			return err
		}
		r.watched = procs.Descendants(ps, a.Watch)
		for _, p := range ps {
			if p.PID == a.Watch {
				r.watched = append(r.watched, p)
			}
		}
	}
	came := false // line by line, or all at the end
	line := func(l string) {
		if n, ok := strings.CutPrefix(l, admin.MarkStep); ok {
			if n, err := strconv.Atoi(n); err == nil {
				r.step(n)
			}
			return
		}
		if old, ok := strings.CutPrefix(l, admin.MarkOld); ok {
			r.kept, _ = base64.StdEncoding.DecodeString(old)
			if _, err := r.Backups.Keep(a.Conf, r.kept); err != nil {
				_, _ = fmt.Fprintln(r.out, "Visor couldn’t keep a copy of the old file:", err)
			}
			return
		}
		_, _ = fmt.Fprintln(r.out, l)
	}
	if err := ctx.Err(); err != nil {
		return err // cancelled while Visor looked: nobody is asked
	}
	res, err := r.Admin.Run(ctx, a.Op, func(l string) { came = true; line(l) })
	if !came && res.Output != "" {
		for _, l := range strings.Split(res.Output, "\n") {
			line(l)
		}
	}
	if err != nil {
		return err
	}
	if res.Code != 0 {
		return AdminError{a.Op.Name(), res.Code}
	}
	return nil
}

// ErrStillThere means something of root's supervisord still runs, so
// nothing is started.
var ErrStillThere = errors.New("something of the old supervisord still runs")

// gone checks that nothing of what was watched is left.
type gone struct{}

func (gone) run(ctx context.Context, r *runner) error {
	var left []string
	for range 20 {
		ps, err := procs.List(ctx)
		if err != nil {
			return err
		}
		left = nil
		for _, w := range r.watched {
			if slices.ContainsFunc(ps, func(p procs.Proc) bool { return p.PID == w.PID && p.Command == w.Command }) {
				left = append(left, fmt.Sprintf("process %d, %s", w.PID, programOf(w.Command)))
			}
		}
		if len(left) == 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
	_, _ = fmt.Fprintln(r.out, "Still running:\n"+strings.Join(left, "\n"))
	return ErrStillThere
}

// programOf is a command without its arguments, which may hold secrets and
// end up in a bug report.
func programOf(command string) string {
	w, _, more := strings.Cut(command, " ")
	if more {
		return w + " …"
	}
	return w
}

// asideNow moves root's files out of the way as they are at that moment.
type asideNow struct{ Conf string }

func (a asideNow) run(ctx context.Context, r *runner) error {
	d, err := config.Resolve(a.Conf)
	if err != nil {
		return err
	}
	inv, err := config.LoadAll(d)
	if err != nil {
		return err
	}
	return moveAside{Aside(d, inv)}.run(ctx, r)
}

// ErrConfigRefused means supervisord's parser doesn't take the change.
var ErrConfigRefused = errors.New("supervisord refuses the changed config")

// checkChange asks supervisord's parser about the changed file before the
// person types a password. The copy lies beside the real one, so paths that
// depend on its folder mean the same.
type checkChange struct {
	Supervisord, Conf, Next, Work string
	Env                           []string
}

func (c checkChange) run(ctx context.Context, r *runner) error {
	if r.Check == nil || c.Supervisord == "" {
		return nil
	}
	f, err := os.CreateTemp(filepath.Dir(c.Conf), ".visor-check-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	_, err = f.WriteString(c.Next)
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if out, ok, ran := r.Check(ctx, c.Supervisord, f.Name(), c.Work, c.Env...); !ran || !ok {
		_, _ = fmt.Fprintln(r.out, strings.ReplaceAll(out, f.Name(), c.Conf))
		return ErrConfigRefused
	}
	return nil
}

// writeConf changes supervisord.conf as this user, with a backup, and takes
// the change back when a later step fails.
type writeConf struct{ Conf, Before, After string }

func (w writeConf) run(_ context.Context, r *runner) error {
	if w.Before == w.After {
		return nil
	}
	if _, err := apply.Write(apply.Local, w.Conf, []byte(w.After), apply.Hash([]byte(w.Before)), r.Backups); err != nil {
		return err
	}
	r.undo = append(r.undo, func(context.Context) error {
		_, err := apply.Write(apply.Local, w.Conf, []byte(w.Before), apply.Hash([]byte(w.After)), r.Backups)
		if err != nil {
			return fmt.Errorf("the old supervisord.conf couldn’t be put back: %w", err)
		}
		return nil
	})
	return nil
}

// restartSelf asks a supervisord this user can reach to restart itself.
type restartSelf struct {
	URL       string
	transport supervisor.Transport
}

func (s restartSelf) String() string { return s.URL }

func (s restartSelf) run(ctx context.Context, _ *runner) error {
	c := supervisor.New(s.transport, supervisor.WithTimeout(30*time.Second))
	defer c.Close()
	return c.Restart(ctx)
}

// ownFolder copies a folder beside itself, all of it or nothing.
type ownFolder struct{ Dir string }

// RenamesClosed reports whether this system lets a user rename a folder they
// can't write to, in a folder that is theirs. macOS 15 was seen to refuse.
func RenamesClosed() bool {
	tmp, err := os.MkdirTemp("", "visor-rename-")
	if err != nil {
		return false
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	from := filepath.Join(tmp, "a")
	return os.Mkdir(from, 0o555) == nil && os.Rename(from, filepath.Join(tmp, "b")) == nil
}

func copyName(dir string) string { return dir + ".visor-copy" }

func (o ownFolder) run(_ context.Context, r *runner) error {
	to := copyName(o.Dir)
	if err := os.RemoveAll(to); err != nil { // from one that broke off
		return err
	}
	r.undo = append(r.undo, func(context.Context) error { return os.RemoveAll(to) })
	return copyTree(o.Dir, to)
}

func copyTree(from, to string) error {
	entries, err := os.ReadDir(from)
	if err != nil {
		return err
	}
	fi, err := os.Stat(from)
	if err != nil {
		return err
	}
	if err := os.Mkdir(to, 0o700); err != nil {
		return err
	}
	for _, e := range entries {
		src, dst := filepath.Join(from, e.Name()), filepath.Join(to, e.Name())
		info, err := os.Lstat(src)
		if err != nil {
			return err
		}
		switch {
		case info.IsDir():
			err = copyTree(src, dst)
		case info.Mode()&os.ModeSymlink != 0:
			var target string
			if target, err = os.Readlink(src); err == nil {
				err = os.Symlink(target, dst)
			}
		case info.Mode().IsRegular():
			var b []byte
			if b, err = os.ReadFile(src); err == nil {
				err = os.WriteFile(dst, b, 0o600)
			}
			if err == nil {
				err = errors.Join(os.Chmod(dst, info.Mode().Perm()), os.Chtimes(dst, info.ModTime(), info.ModTime()))
			}
		default:
			err = fmt.Errorf("%s isn’t a file or a folder", src)
		}
		if err != nil {
			return err
		}
	}
	return os.Chmod(to, fi.Mode().Perm()|0o700)
}

// useCopy puts the copy in the folder's place.
type useCopy struct{ Dir string }

func (u useCopy) run(_ context.Context, r *runner) error {
	old := asideName(u.Dir)
	if err := os.Rename(u.Dir, old); err != nil {
		return err
	}
	if err := os.Rename(copyName(u.Dir), u.Dir); err != nil {
		return errors.Join(err, os.Rename(old, u.Dir))
	}
	_, _ = fmt.Fprintf(r.out, "The old folder is now %s\n", old)
	return nil
}
