package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"golang.org/x/sys/unix"

	"github.com/touhidurabir/visor/internal/admin"
	"github.com/touhidurabir/visor/internal/doctor"
	"github.com/touhidurabir/visor/internal/fix"
	"github.com/touhidurabir/visor/internal/platform"
	"github.com/touhidurabir/visor/internal/procs"
)

// EventFix carries the progress of the running fix (fix.Progress).
const EventFix = "visor:fix"

func init() { application.RegisterEvent[fix.Progress](EventFix) }

var (
	// ErrFixRunning: one fix at a time on this computer.
	ErrFixRunning = errors.New("Visor is already working on this") //nolint:staticcheck // shown as a sentence
	// ErrFixChanged: what the person was shown isn't what would run now.
	ErrFixChanged = errors.New("something changed. Look again before you start")
)

// fixHost is what the fixes ask this computer, so tests never reach the
// real Homebrew, launchd or process list.
type fixHost struct {
	mac, arm        bool
	prefix          string                     // this Mac's Homebrew folder; "" means the chip's usual one
	brewAt          func(prefix string) string // a Homebrew's brew, or ""
	devTools        func() bool
	installDevTools func() error
	loaded          func(context.Context) bool
	procs           func(context.Context) ([]procs.Proc, error)
	check           func(ctx context.Context, supervisord, conf, work string, env ...string) (out string, ok, ran bool)
	// systemJob and userJob are the launchd job that runs pid, for the whole
	// Mac or for this user. ok is false when launchd couldn't be asked.
	systemJob, userJob func(ctx context.Context, pid int) (label string, ok bool)
	admin              admin.Runner
	root               int // root's user number: 0, or the tester's in tests
	// Linux: whether systemd has a service, what it said since a fix began, whether a
	// path is root's alone, and whether there is a pkexec to ask with.
	unitKnown func(ctx context.Context, unit string) bool
	journal   func(ctx context.Context, unit string, since time.Time) string
	rootOnly  func(path string) error
	renames   func() bool // a folder this user can't write to can be renamed
	canAsk    func() bool
}

// openedConf is a supervisord.conf Visor changed to be let in.
type openedConf struct{ path, before, after string }

func realFixHost() fixHost {
	h := fixHost{
		mac: platform.Current() == platform.Darwin, arm: fix.AppleSilicon(),
		brewAt: func(prefix string) string {
			p, err := platform.LookPath(filepath.Join(prefix, "bin", "brew"), nil)
			if err != nil {
				return ""
			}
			return p
		},
		devTools: fix.DevTools, installDevTools: fix.InstallDevTools, loaded: fix.Loaded,
		procs: procs.List, check: fix.CheckConfig, systemJob: fix.SystemJob, userJob: fix.UserJob, admin: admin.System(),
		unitKnown: fix.UnitKnown, journal: fix.Journal, rootOnly: admin.RootOnly, renames: fix.RenamesClosed,
		canAsk: admin.CanAsk,
	}
	return testFixHost(h)
}

// brew is the Homebrew that belongs to this Mac's chip.
func (h fixHost) brew() fix.Brew {
	prefix := h.prefix
	if prefix == "" {
		if prefix = "/usr/local"; h.arm {
			prefix = "/opt/homebrew"
		}
	}
	return fix.Brew{Prefix: prefix, Bin: h.brewAt(prefix)}
}

// brews are the Homebrews a config can come from: on Apple Silicon there
// may also be an Intel one.
func (h fixHost) brews() []fix.Brew {
	if !h.mac {
		return nil
	}
	out := []fix.Brew{h.brew()}
	if h.prefix == "" && h.arm {
		out = append(out, fix.Brew{Prefix: "/usr/local", Bin: h.brewAt("/usr/local")})
	}
	return out
}

// LeftView is a program that runs on without a supervisord.
type LeftView struct {
	Program string
	PID     int
	Command string
	Mine    bool
	Owner   string
}

// GuideView is what stands in the way of a fix, and what to do about it.
// The page words "homebrew" itself.
type GuideView struct {
	ID       fix.Guide
	Title    string
	Text     string
	Commands string
}

// fixRun is the fix that runs now.
type fixRun struct {
	cancel context.CancelFunc
	mu     sync.Mutex
	plan   *fix.Plan
	states []string
	lines  []string
}

// RunningView is a fix in progress, for a window that opens halfway. Plan
// is nil when none runs.
type RunningView struct {
	Plan   *fix.Plan
	States []string // per step: "", "run", "done" or "failed"
	Output string
}

// begin takes the one place for a fix. It returns ErrFixRunning when it is
// taken.
func (s *DoctorService) begin() (context.Context, *fixRun, func(), error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.running != nil {
		return nil, nil, nil, ErrFixRunning
	}
	ctx, cancel := context.WithCancel(context.Background())
	r := &fixRun{cancel: cancel}
	s.running = r
	return ctx, r, func() {
		cancel()
		s.mu.Lock()
		s.running = nil
		s.mu.Unlock()
	}, nil
}

// shownLines is how many lines of output a window that opens halfway gets.
const shownLines = 200

func (r *fixRun) note(p fix.Progress) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.states[p.Step] = p.State
	if p.Output != "" {
		r.lines = append(r.lines, strings.Split(p.Output, "\n")...)
		if len(r.lines) > shownLines {
			r.lines = slices.Clone(r.lines[len(r.lines)-shownLines:])
		}
	}
}

// Running is the fix that runs now.
func (s *DoctorService) Running() RunningView {
	s.mu.Lock()
	r := s.running
	s.mu.Unlock()
	if r == nil {
		return RunningView{}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return RunningView{Plan: r.plan, States: slices.Clone(r.states), Output: strings.Join(r.lines, "\n")}
}

// CancelFix stops the running fix. A step that runs as the administrator
// can't be stopped and goes on.
func (s *DoctorService) CancelFix() {
	s.mu.Lock()
	r := s.running
	s.mu.Unlock()
	if r == nil {
		return
	}
	r.mu.Lock()
	admin := false
	for i, st := range r.states {
		admin = admin || st == "run" && r.plan.Steps[i].Admin
	}
	r.mu.Unlock()
	if !admin {
		r.cancel()
	}
}

// diagnose is the checks for an AI tool: no fix, no key, no process list.
func (s *DoctorService) diagnose() DoctorView { return s.check().view }

// look runs the checks, looks at the processes, and adds to the view what
// Visor can do.
func (s *DoctorService) look() checked {
	c := s.check()
	s.addProcesses(&c)
	plans, guide, failure := s.plans(c)
	c.view.Fixes, c.view.Guide, c.view.Failure = plans, guide, failure
	return c
}

// confPath is the config a supervisord here would run: the one found, or
// the one Homebrew's install will make.
func (s *DoctorService) confPath(c checked) string {
	if c.d.ConfigPath != "" {
		return c.d.ConfigPath
	}
	if s.settings.envPath != "" {
		return s.settings.envPath
	}
	if s.fixes.mac {
		return filepath.Join(s.fixes.brew().Prefix, "etc", "supervisord.conf")
	}
	return ""
}

func (s *DoctorService) addProcesses(c *checked) {
	conf := s.confPath(*c)
	if conf == "" {
		return
	}
	ps, err := s.fixes.procs(context.Background())
	if err != nil {
		return
	}
	c.alive = procs.Using(ps, conf, procs.Cwd)
	if b, err := os.ReadFile(c.d.PidFile); err == nil {
		for i, a := range c.alive {
			c.alive[i].Guess = a.Guess && strings.TrimSpace(string(b)) != strconv.Itoa(a.PID) // its own pid file names it
		}
	}
	c.left = procs.LeftRunning(ps, procs.Programs(c.all), procs.Cwd)
	for _, l := range c.left {
		c.view.Left = append(c.view.Left, LeftView{Program: l.Program, PID: l.PID, Command: l.Command, Mine: l.Mine, Owner: fix.UserName(l.UID)})
	}
	c.view.LeftKey = leftKey(c.left)
	if others := slices.DeleteFunc(slices.Clone(c.left), func(l procs.Left) bool { return l.Mine }); len(others) > 0 {
		c.view.LeftCommand = killCommand(others, func(l procs.Left) (int, bool) { return l.PID, l.Mine })
	}
	if sure := slices.DeleteFunc(slices.Clone(c.alive), guessed); len(sure) > 1 {
		for _, a := range sure {
			c.view.Doubled = append(c.view.Doubled, fmt.Sprintf("process %d, of %s", a.PID, fix.UserName(a.UID)))
		}
	}
}

func guessed(s procs.Supervisord) bool { return s.Guess }

func leftKey(left []procs.Left) string {
	if len(left) == 0 {
		return ""
	}
	h := sha256.New()
	for _, l := range left {
		_, _ = fmt.Fprintf(h, "%d %s\n", l.PID, l.Command)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// plans are the fixes for c, or what stands in their way.
func (s *DoctorService) plans(c checked) ([]fix.Plan, *GuideView, *fix.Explanation) {
	ctx := context.Background()
	sit := c.report.Situation
	switch {
	case sit == doctor.Denied && s.fixes.mac:
		return s.rootPlans(ctx, c)
	case sit == doctor.Ready || sit == doctor.NotWritable:
		if p, ok := s.undoPlan(c); ok {
			return []fix.Plan{p}, nil, nil
		}
	}
	if sit == doctor.Ready || sit == doctor.NoConf || sit == doctor.Auth {
		return nil, nil, nil
	}
	if !s.fixes.mac && (c.view.Linux == nil || c.view.Linux.SystemService || sit == doctor.NoSup || sit == doctor.Denied) {
		return s.linuxPlans(ctx, c)
	}
	home, _ := os.UserHomeDir()
	if sit == doctor.NotWritable && !c.report.IncludeMissing {
		return s.ownFolderPlan(c, home), nil, nil
	}
	f := fix.MacFacts{
		Situation: sit, NoBrew: !s.fixes.mac, Arm: s.fixes.arm,
		Supervisord: c.bin, D: c.d, Home: home, Chosen: s.rt.Settings().ConfigPath != "" || s.settings.envPath != "",
		IncludeDir: c.report.IncludeDir, Alive: c.alive, Left: c.left,
	}
	f.IncludeMissing = c.report.IncludeMissing
	f.CanCreate = f.IncludeMissing && fix.CanCreate(f.IncludeDir)
	if s.fixes.mac {
		f.Brew, f.Brews = s.fixes.brew(), s.fixes.brews()
		f.BrewWritable = f.Brew.Bin != "" && platform.DirWritable(f.Brew.Prefix+"/bin")
		if sit == doctor.NoSup {
			f.DevTools = s.fixes.arm || s.fixes.devTools()
		}
	}
	if sit == doctor.Down {
		f.Loaded = s.fixes.mac && s.fixes.loaded(ctx)
		f.Aside = fix.Aside(c.d, c.all)
		f.Check, f.Unchecked = s.verdict(ctx, c)
		f.Work = s.workDir(c)
		if len(c.alive) > 0 {
			f.Started, _ = procs.StartTime(ctx, c.alive[0].PID)
			label, ok := s.fixes.userJob(ctx, c.alive[0].PID)
			// In doubt, launchd or systemd --user gets the time to start it first.
			f.Job = label != "" || !ok || !s.fixes.mac
		}
	}
	plan, guide := fix.PlanMac(f)
	return offer(c, plan, guide, f.Check, f.Unchecked, f.Brew)
}

// offer is one plan, or what stands in its way.
func offer(c checked, plan fix.Plan, guide fix.Guide, mistake, unchecked string, brew fix.Brew) ([]fix.Plan, *GuideView, *fix.Explanation) {
	switch {
	case guide == fix.GuideConfig:
		e := fix.Explain(fix.Failure{Fix: fix.Start, ConfigCheck: mistake, Facts: fix.Facts{Config: c.d.ConfigPath}})
		e.What = "Visor checked your configs, and supervisord can’t start with them."
		return nil, nil, &e
	case guide == fix.GuideUnchecked:
		v := &GuideView{ID: guide, Title: "Visor won’t restart it",
			Text: "Visor can’t tell whether supervisord would start again, so it doesn’t stop it: " + unchecked + ". Restart it yourself when its programs may stop."}
		if len(c.alive) > 0 && c.report.Situation == doctor.Down {
			v.Commands = killCommand(c.alive, func(a procs.Supervisord) (int, bool) { return a.PID, a.UID == os.Getuid() }) + "   # then start it the way you did before"
		}
		return nil, v, nil
	case guide != "":
		return nil, guideView(guide, c, brew), nil
	case plan.ID == "":
		return nil, nil, nil
	}
	return []fix.Plan{plan}, nil, nil
}

// linuxPlans are the fixes for the system's own supervisord, which the
// distro's package runs as root.
func (s *DoctorService) linuxPlans(ctx context.Context, c checked) ([]fix.Plan, *GuideView, *fix.Explanation) {
	if c.view.Linux == nil {
		return nil, nil, nil
	}
	f := fix.LinuxFacts{Situation: c.report.Situation, Distro: platform.Distro{Name: c.view.Linux.Distro, Family: platform.Family(c.view.Linux.Family)},
		D: c.d, Inv: c.all, User: c.view.User, UID: os.Getuid(), Unit: c.view.Linux.Service, Alive: c.alive, Left: c.left, Root: s.fixes.root}
	if c.report.Situation != doctor.NoSup {
		f.Content, _ = os.ReadFile(c.d.ConfigPath)
		f.UnitKnown = s.fixes.unitKnown(ctx, f.Unit)
		f.Closed = s.fixes.rootOnly(c.d.ConfigPath) == nil
		f.Check, f.Unchecked = s.verdict(ctx, c)
	}
	plan, guide := fix.PlanLinux(f)
	return offer(c, plan, guide, f.Check, f.Unchecked, fix.Brew{})
}

// rootPlans are the two ways in to root's supervisord on a Mac, the safer
// one first, or why neither is offered.
func (s *DoctorService) rootPlans(ctx context.Context, c checked) ([]fix.Plan, *GuideView, *fix.Explanation) {
	content, err := os.ReadFile(c.d.ConfigPath)
	if err != nil {
		return nil, nil, nil
	}
	f := fix.RootFacts{D: c.d, Inv: c.all, Content: content, Supervisord: c.bin, Brews: s.fixes.brews(),
		User: c.view.User, UID: os.Getuid(), Alive: c.alive, Root: s.fixes.root, Work: s.workDir(c), Env: s.checkEnv(c)}
	f.Check, f.Unchecked = s.verdict(ctx, c)
	if len(c.alive) > 0 {
		f.Started, _ = procs.StartTime(ctx, c.alive[0].PID)
		label, ok := s.fixes.systemJob(ctx, c.alive[0].PID)
		f.Label, f.LabelUnknown = label, !ok
	}
	var plans []fix.Plan
	take, no := fix.PlanTakeover(f)
	if no == "" {
		plans = append(plans, take)
	}
	open, noOpen := fix.PlanOpenSocket(f)
	if noOpen == "" {
		plans = append(plans, open)
	}
	if len(plans) == 0 {
		return nil, &GuideView{ID: fix.GuideRoot, Title: "Visor can’t do this one for you", Text: string(no)}, nil
	}
	return plans, nil, nil
}

// undoPlan takes back the change that let Visor in, as long as the file is
// still what Visor made it and supervisord could start again.
func (s *DoctorService) undoPlan(c checked) (fix.Plan, bool) {
	s.mu.Lock()
	o := s.opened
	s.mu.Unlock()
	if o == nil || o.path != c.d.ConfigPath || c.d.Transport == nil || (!s.fixes.mac && c.view.Linux == nil) {
		return fix.Plan{}, false
	}
	if now, err := os.ReadFile(o.path); err != nil || string(now) != o.after {
		return fix.Plan{}, false
	}
	if mistake, unchecked := s.verdict(context.Background(), c); mistake != "" || unchecked != "" {
		return fix.Plan{}, false
	}
	if !s.fixes.mac {
		p, err := fix.PlanLinuxUndoConf(o.path, o.before, o.after, c.view.Linux.Service, fix.StopTime(c.all))
		return p, err == nil
	}
	return fix.PlanUndoConf(o.path, o.before, o.after, c.d.Transport, c.bin, s.workDir(c), s.checkEnv(c)...), true
}

// ownFolderPlan makes a config folder that isn't this user's theirs, when
// supervisord is theirs and the folder above it is.
func (s *DoctorService) ownFolderPlan(c checked, home string) []fix.Plan {
	dir := c.report.IncludeDir
	fi, err := os.Lstat(dir)
	if err != nil || !fi.IsDir() || !platform.DirWritable(filepath.Dir(dir)) || !doctor.SafeFolder(dir, c.d.ConfigPath, home) ||
		len(c.alive) != 1 || c.alive[0].UID != os.Getuid() || c.alive[0].Guess || !s.fixes.renames() {
		return nil
	}
	return []fix.Plan{fix.PlanOwnFolder(dir, len(c.inv.Files))}
}

// verdict is what supervisord's own parser says is wrong with the config,
// or why it can't be asked. Both are "" when the config is fine.
func (s *DoctorService) verdict(ctx context.Context, c checked) (mistake, unchecked string) {
	if c.bin == "" || c.d.ConfigPath == "" {
		return "", "supervisord isn’t installed for you, so Visor can’t ask it"
	}
	for _, f := range c.all.Files {
		if errors.Is(f.Err, os.ErrPermission) {
			return "", "only the administrator can read " + filepath.Base(f.Path)
		}
	}
	switch out, ok, ran := s.fixes.check(ctx, c.bin, c.d.ConfigPath, s.workDir(c), s.checkEnv(c)...); {
	case !ran:
		return "", fix.WhyUnchecked(out)
	case !ok:
		return out, ""
	}
	return "", ""
}

// workDir is the folder supervisord runs in, which relative paths in a
// config start from: that of the one that runs, / for a service, and else
// the config's own, where a person starts it.
func (s *DoctorService) workDir(c checked) string {
	if len(c.alive) > 0 {
		if dir := procs.Cwd(c.alive[0].PID); dir != "" {
			return dir
		}
	}
	_, brew := fix.StartCommand(c.d, c.bin, s.fixes.brews())
	if brew != nil || c.view.Linux != nil && c.view.Linux.SystemService {
		return "/"
	}
	return filepath.Dir(c.d.ConfigPath)
}

// checkEnv is the environment supervisord reads its config with: Visor's own
// (nil) only when Visor starts it.
func (s *DoctorService) checkEnv(c checked) []string {
	if len(c.alive) > 0 && c.alive[0].UID == s.fixes.root || c.view.Linux != nil && c.view.Linux.SystemService {
		return fix.ServiceEnv()
	}
	if _, brew := fix.StartCommand(c.d, c.bin, s.fixes.brews()); brew != nil {
		return fix.LoginEnv()
	}
	return nil
}

func guideView(g fix.Guide, c checked, brew fix.Brew) *GuideView {
	v := &GuideView{ID: g}
	switch g {
	case fix.GuideHomebrewOwner:
		owner := brewOwner(brew.Prefix)
		v.Title = "Homebrew isn’t yours to use"
		v.Text = "Visor installs supervisord with Homebrew, and Homebrew on this Mac belongs to " + owner + ". Ask " + owner + " to install supervisor, or to open Visor themselves."
		v.Commands = "brew install supervisor"
	case fix.GuideDevTools:
		v.Title = "First, Apple’s developer tools"
		v.Text = "On an Intel Mac, Homebrew builds supervisord and Python itself. For that it needs Apple’s developer tools, which are free. Apple’s own installer opens and asks what it needs."
		v.Commands = "xcode-select --install"
	case fix.GuideAliveOther:
		if slices.ContainsFunc(c.alive, guessed) {
			a := c.alive[slices.IndexFunc(c.alive, guessed)]
			v.Title = "A supervisord runs that may be this one"
			v.Text = fmt.Sprintf("It was started with the bare name %s (process %d, of %s), and Visor can’t tell whether that is this config. If it is, stop it first, then check again. If it belongs to something else, leave it alone and start yours in a terminal.", filepath.Base(a.Config), a.PID, fix.UserName(a.UID))
			v.Commands = c.view.StartCommand
			break
		}
		v.Title = "A supervisord already runs with this config"
		var who []string
		for _, a := range c.alive {
			who = append(who, fmt.Sprintf("process %d, of %s", a.PID, fix.UserName(a.UID)))
		}
		v.Text = "Visor can’t reach it (" + strings.Join(who, "; ") + "), and it won’t start a second one: every program would run twice. Stop that one first, then check again."
		v.Commands = killCommand(c.alive, func(a procs.Supervisord) (int, bool) { return a.PID, a.UID == os.Getuid() })
	case fix.GuideLeftOther:
		v.Title = "Programs are still running from before"
		v.Text = "An earlier supervisord was stopped, but these weren’t, and they aren’t yours to stop. Starting supervisord now would run them twice. Stop them first, then check again."
		v.Commands = killCommand(c.left, func(l procs.Left) (int, bool) { return l.PID, l.Mine })
	}
	return v
}

func killCommand[T any](ps []T, of func(T) (pid int, mine bool)) string {
	cmd, sudo := "kill", ""
	for _, p := range ps {
		pid, mine := of(p)
		if !mine {
			sudo = "sudo "
		}
		cmd += " " + strconv.Itoa(pid)
	}
	return sudo + cmd
}

func brewOwner(prefix string) string {
	if fi, err := os.Stat(filepath.Join(prefix, "bin")); err == nil {
		if o := ownerName(fi); o != "" {
			return o
		}
	}
	return "another user"
}

// Fix runs the fix with this id. key is the Key of the plan the person was
// shown: another plan never runs. It returns when the fix has ended, with
// the checks after it; view.Failure says why it didn't work.
func (s *DoctorService) Fix(id, key string) (DoctorView, error) {
	ctx, run, end, err := s.begin()
	if err != nil {
		return DoctorView{}, err
	}
	ended := func() {}
	defer func() { end(); ended() }() // in this order: a window that hears of the end may ask at once
	before := s.look()
	i := slices.IndexFunc(before.view.Fixes, func(p fix.Plan) bool { return string(p.ID) == id && p.Key == key })
	if i < 0 || key == "" {
		return before.view, ErrFixChanged
	}
	plan := before.view.Fixes[i]
	// A window that opened halfway didn't start this fix: tell it, too.
	ended = func() { s.emit(EventFix, fix.Progress{Fix: plan.ID, State: "end"}) }
	run.mu.Lock()
	run.plan, run.states = &plan, make([]string, len(plan.Steps))
	run.mu.Unlock()

	began := time.Now()
	mark := doctor.LogSize(before.d.LogFile) // the explanation shows only what this fix writes
	done := func() {}
	env := fix.Env{Path: platform.LoginPATH(), Admin: s.fixes.admin, Backups: s.rt.backups(), Check: s.fixes.check}
	res := fix.Run(ctx, plan, env, func(p fix.Progress) {
		if p.State == "run" && p.Output == "" {
			// Visor does this: "supervisord is back" isn't somebody else's
			// doing. Per step, because an install can take an hour.
			done()
			done = s.rt.recordAct(expectation{daemon: true}, minRestartGrace)
		}
		run.note(p)
		s.emit(EventFix, p)
	})
	defer func() { done() }()
	if ctx.Err() != nil {
		return s.look().view, nil // cancelled: the person knows
	}
	if res.Err == nil {
		for deadline := time.Now().Add(s.startWait); !worked(plan.ID, s.check().view) && time.Now().Before(deadline); {
			time.Sleep(300 * time.Millisecond)
		}
	}
	after := s.look()
	if worked(plan.ID, after.view) {
		_ = s.rt.Reconnect() // the dashboard picks it up now, not at the next poll
		s.remember(plan, res, after)
		v := s.look().view // with Put it back, when there is something to put back
		v.Note = s.note(plan, after)
		return v, nil
	}
	e := fix.Explain(s.failure(plan, res, before, after, mark, began))
	after.view.Failure = &e
	return after.view, nil
}

// worked reports whether the checks say the fix did its job. An exit code
// doesn't: brew services start succeeds when supervisord dies straight
// after.
func worked(id fix.ID, v DoctorView) bool {
	switch id {
	case fix.Folder:
		return !v.IncludeMissing
	case fix.OwnFolder:
		return v.Situation != string(doctor.NotWritable)
	case fix.UndoConf:
		return v.Situation == string(doctor.Denied)
	case fix.Takeover, fix.OpenSocket:
		return answers(v)
	case fix.Setup:
		return answers(v) || v.Situation == string(doctor.Auth)
	}
	return v.Situation != string(doctor.Down) && v.Situation != string(doctor.NoSup) && v.Situation != string(doctor.NoConf)
}

// remember keeps what Put it back needs.
func (s *DoctorService) remember(p fix.Plan, res fix.Result, after checked) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch p.ID {
	case fix.OpenSocket:
		s.opened = &openedConf{path: p.File, before: p.Before, after: p.After}
	case fix.Setup:
		if now, err := os.ReadFile(after.d.ConfigPath); err == nil && len(res.Kept) > 0 {
			s.opened = &openedConf{path: after.d.ConfigPath, before: string(res.Kept), after: string(now)}
		}
	case fix.UndoConf, fix.Takeover:
		s.opened = nil
	}
}

// note is what a fix that worked leaves to know.
func (s *DoctorService) note(p fix.Plan, c checked) string {
	switch p.ID {
	case fix.Takeover:
		n := "supervisord now runs as you, and Visor can manage it."
		for _, name := range fix.LostPrograms(c.all, c.view.User, os.Getuid()) {
			n += " “" + name + "” runs as another user, which only the administrator’s supervisord can do."
		}
		if fi, err := os.Stat(filepath.Join(s.fixes.brew().Prefix, "Cellar", "supervisor")); err == nil && ownerName(fi) == "root" {
			n += " Homebrew gave some of supervisor’s own folders to root earlier, so the next brew upgrade may ask you to remove them."
		}
		return n
	case fix.Setup:
		if !s.fixes.mac {
			return "supervisord is installed and running, and Visor can manage it. The folder for your programs stays the administrator’s, so your system asks for your password when you save one."
		}
	case fix.OpenSocket:
		return "supervisord still runs as the administrator, and only you get access to it."
	case fix.OwnFolder:
		return "The config folder is yours now. The old one is beside it, under a new name."
	}
	return ""
}

// failure gathers what can explain why plan didn't work.
func (s *DoctorService) failure(plan fix.Plan, res fix.Result, before, after checked, mark int64, began time.Time) fix.Failure {
	f := fix.Failure{Fix: plan.ID, Step: res.Step, Err: res.Err, Output: res.Output, Undone: res.Undone, NotUndone: res.NotUndone, Commands: plan.Commands,
		Facts: fix.Facts{Config: after.d.ConfigPath, Others: after.alive, BrewOwner: brewOwner(s.fixes.brew().Prefix)}}
	logFile := after.d.LogFile
	if logFile != before.d.LogFile {
		mark = 0
	}
	f.Log = doctor.LogSince(logFile, mark, 20)
	f.ConfigCheck, _ = s.verdict(context.Background(), after)
	if after.view.Linux != nil && after.view.Linux.SystemService {
		f.Journal = s.fixes.journal(context.Background(), after.view.Linux.Service, began)
	}
	var st unix.Statfs_t
	if unix.Statfs(filepath.Dir(s.confPath(after)), &st) == nil {
		f.Facts.DiskFree = uint64(st.Bavail) * uint64(st.Bsize) //nolint:gosec // sizes are never negative
	}
	return f
}

// stopLeftWait is how long programs get to stop before Visor says which are
// still there. It never kills them.
const stopLeftWait = 30 * time.Second

// StopLeft stops this user's programs that run on without a supervisord.
// key is the LeftKey of the list the person was shown.
func (s *DoctorService) StopLeft(key string) (DoctorView, error) {
	ctx, _, end, err := s.begin()
	if err != nil {
		return DoctorView{}, err
	}
	defer end()
	c := s.look()
	if key == "" || key != c.view.LeftKey {
		return c.view, ErrFixChanged
	}
	mine := slices.DeleteFunc(slices.Clone(c.left), func(l procs.Left) bool { return !l.Mine })
	if _, err := procs.Stop(ctx, mine, stopLeftWait); err != nil && ctx.Err() == nil {
		return s.look().view, err
	}
	return s.look().view, nil
}

// OpenTerminal opens a terminal that shows the commands of the plan with
// this key, for a desktop without a password window. Nothing is run in it.
func (s *DoctorService) OpenTerminal(key string) error {
	plans := s.look().view.Fixes
	i := slices.IndexFunc(plans, func(p fix.Plan) bool { return p.Key == key })
	if i < 0 || key == "" {
		return ErrFixChanged
	}
	return s.terminal("Visor shows these commands here and doesn’t run them. Then go back to Visor and check again.\n\n" + plans[i].Commands)
}

// showInTerminal opens the desktop's terminal with text in it.
func showInTerminal(text string) error {
	cmd, ok := platform.TerminalCmd(exec.LookPath, text)
	if !ok {
		return errors.New("Visor found no terminal to open. Copy the commands and open one yourself") //nolint:staticcheck // shown as a sentence
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

// OpenGuide opens what a guide's button is for: Homebrew's page, or Apple's
// installer for its developer tools. The page can't choose an address.
func (s *DoctorService) OpenGuide(name string) error {
	switch name {
	case "homebrew":
		return s.openURL("https://brew.sh")
	case "devtools":
		return s.fixes.installDevTools()
	}
	return errors.New("no such guide")
}

func openInBrowser(url string) error {
	if a := application.Get(); a != nil {
		return a.Browser.OpenURL(url)
	}
	return nil
}

// QuitGuard is Wails' ShouldQuit: while a fix runs, it asks first.
func QuitGuard(s *DoctorService) func() bool {
	return quitGuard(func() bool { return s.Running().Plan != nil }, askQuit, func() { application.Get().Quit() })
}

// quitGuard can't wait for the answer, because Wails calls it on the main
// thread: it says no, and "Quit anyway" quits again.
func quitGuard(busy func() bool, ask func(answer func(quit bool)), quit func()) func() bool {
	var mu sync.Mutex
	anyway, asking := false, false
	return func() bool {
		mu.Lock()
		defer mu.Unlock()
		if anyway || !busy() {
			return true
		}
		if !asking {
			asking = true
			go ask(func(yes bool) {
				mu.Lock()
				asking, anyway = false, yes
				mu.Unlock()
				if yes {
					quit()
				}
			})
		}
		return false
	}
}

func askQuit(answer func(quit bool)) {
	d := application.Get().Dialog.Question().SetTitle("Visor is still working").
		SetMessage("If you quit now, what it started may stop halfway.")
	keep := d.AddButton("Keep working").OnClick(func() { answer(false) })
	d.AddButton("Quit anyway").OnClick(func() { answer(true) })
	d.SetDefaultButton(keep)
	d.SetCancelButton(keep)
	d.Show()
}
