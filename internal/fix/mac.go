package fix

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/touhidurabir/visor/internal/config"
	"github.com/touhidurabir/visor/internal/doctor"
	"github.com/touhidurabir/visor/internal/platform"
	"github.com/touhidurabir/visor/internal/procs"
)

// Brew is one Homebrew: its folder and its program ("" when it has none).
type Brew struct{ Prefix, Bin string }

// MacFacts are what the fixes without an administrator depend on. Linux
// uses them too, for a supervisord the person runs themselves: its Brew is
// empty and NoBrew is set.
type MacFacts struct {
	Situation doctor.Situation
	NoBrew    bool // not a Mac: nothing is installed with Homebrew
	Arm       bool // Apple Silicon
	Brew      Brew // this Mac's own Homebrew, which Setup uses
	// Brews are all that could have made the config.
	Brews        []Brew
	BrewWritable bool
	DevTools     bool // Apple's developer tools are there (Intel builds need them)

	Supervisord string
	D           config.Discovery
	Chosen      bool // the person chose the config, Visor didn't just find it
	Home        string
	IncludeDir  string
	// IncludeMissing: IncludeDir isn't there. CanCreate: this user could.
	IncludeMissing, CanCreate bool

	Loaded bool                // launchd has Homebrew's job for supervisord
	Alive  []procs.Supervisord // supervisords on this config, though nothing answers
	// Started is when Alive[0] started, to know it again.
	Started string
	Left    []procs.Left
	Aside   []string // root's old log and pid files in this user's folders
	Check   string   // what supervisord's parser says is wrong
	// Unchecked says why the parser couldn't be asked, "" when it was. What
	// runs is never stopped then: nobody knows whether it comes back.
	Unchecked string
	// Work is the folder supervisord runs in.
	Work string
	// Job: launchd runs Alive[0] for this user, and starts it again.
	Job bool
}

var brewEnv = []string{"HOMEBREW_NO_AUTO_UPDATE=1", "HOMEBREW_NO_ASK=1", "NONINTERACTIVE=1", "HOMEBREW_NO_ENV_HINTS=1"}

const (
	folderStep = "Create the folder your programs go in"
	startStep  = "Start it, now and every time you log in"
	// startTimeout bounds a start (brew services can take a while).
	startTimeout = 60 * time.Second
	// launchdWait is how long launchd gets to start its job again by
	// itself: it waits 10 seconds between two starts.
	launchdWait = 15 * time.Second
)

// PlanMac picks the fix for f, or the guide that says what is in the way.
// Both are empty when there is nothing to do here.
func PlanMac(f MacFacts) (Plan, Guide) {
	switch f.Situation {
	case doctor.NoSup:
		return planSetup(f)
	case doctor.Down:
		return planStart(f)
	case doctor.NotWritable:
		if !canCreateFolder(f) {
			return Plan{}, ""
		}
		p := Plan{ID: Folder, Title: "Create the folder", Button: "Create it", Meta: "No password needed.", Commands: "mkdir -p " + shellQuote(f.IncludeDir)}
		p.add(Step{Title: folderStep, Detail: f.IncludeDir}, makeDir{f.IncludeDir})
		return p.seal(), ""
	}
	return Plan{}, ""
}

func canCreateFolder(f MacFacts) bool {
	return f.IncludeMissing && f.CanCreate && doctor.SafeFolder(f.IncludeDir, f.D.ConfigPath, f.Home)
}

// blocked says why nothing may be started: somebody else's supervisord
// runs this config, or somebody else's programs of it are left running.
func blocked(f MacFacts) Guide {
	for _, s := range f.Alive {
		if s.UID != os.Getuid() || s.Guess {
			return GuideAliveOther
		}
	}
	for _, l := range f.Left {
		if !l.Mine {
			return GuideLeftOther
		}
	}
	return ""
}

func planSetup(f MacFacts) (Plan, Guide) {
	switch {
	case f.NoBrew:
		return Plan{}, ""
	case f.Brew.Bin == "" && f.Arm:
		return Plan{}, GuideHomebrew
	case f.Brew.Bin == "":
		return Plan{}, GuideHomebrewIntel
	case !f.BrewWritable:
		return Plan{}, GuideHomebrewOwner
	case !f.Arm && !f.DevTools:
		return Plan{}, GuideDevTools
	case len(f.Alive) > 0:
		return Plan{}, GuideAliveOther
	}
	if g := blocked(f); g != "" {
		return Plan{}, g
	}
	dir := filepath.Join(f.Brew.Prefix, "etc", "supervisor.d") // what Homebrew's config includes
	conf := filepath.Join(f.Brew.Prefix, "etc", "supervisord.conf")
	p := Plan{ID: Setup, Title: "Set up supervisord", Button: "Set up supervisord", Left: f.Left,
		Meta: "No password needed. Homebrew downloads supervisord and the Python it runs on."}
	install := Step{Title: "Install it with Homebrew", Detail: "It keeps programs running in the background"}
	if !f.Arm {
		p.Badge, p.Button, p.Meta = "Intel Mac", "Set up anyway", "No password needed. You can cancel at any time."
		p.Warnings = []string{"Homebrew no longer has ready-made packages for Intel Macs, so this can take an hour or more, and it can fail. Homebrew plans to stop working on Intel Macs in or after September 2027."}
		install.Detail = "Builds Python and OpenSSL on this Mac first"
	}
	p.add(install, command{Cmd{Path: f.Brew.Bin, Args: []string{"install", "supervisor"}, Env: brewEnv}})
	p.Commands = "HOMEBREW_NO_AUTO_UPDATE=1 brew install supervisor\n"
	if own := f.D.ConfigPath; f.Chosen && own != "" && own != conf {
		if f.D.NoDaemon || f.D.Transport == nil {
			return Plan{}, "" // started from here it would end with the fix, or Visor couldn't reach it
		}
		p.Commands += "supervisord -c " + shellQuote(own)
		p.add(Step{Title: "Start it as you", Detail: own}, startOnce{Conf: own, Cmd: Cmd{Path: filepath.Join(f.Brew.Prefix, "bin", "supervisord"), Args: []string{"-c", own}, Timeout: startTimeout, Dir: filepath.Dir(own)}})
		return p.seal(), ""
	}
	p.add(Step{Title: folderStep, Detail: dir}, makeDir{dir})
	p.add(Step{Title: startStep}, startOnce{Conf: conf, Cmd: brewServices(f.Brew, "start")})
	p.Commands += "mkdir -p " + shellQuote(dir) + "\nbrew services start supervisor"
	return p.seal(), ""
}

func brewServices(b Brew, verb string) Cmd {
	return Cmd{Path: b.Bin, Args: []string{"services", verb, "supervisor"}, Env: brewEnv, Timeout: startTimeout}
}

// StartCommand is the command a person would type to start supervisord with
// d's config. Homebrew's own config goes through `brew services`, so it
// also starts after a restart of the Mac; brew is that Homebrew, or nil.
func StartCommand(d config.Discovery, supervisord string, brews []Brew) (shown string, brew *Brew) {
	for i, b := range brews {
		if b.Bin != "" && d.ConfigPath == filepath.Join(b.Prefix, "etc", "supervisord.conf") && under(supervisord, b.Prefix) && !d.NoDaemon {
			return "brew services start supervisor", &brews[i]
		}
	}
	return "supervisord -c " + shellQuote(d.ConfigPath), nil
}

// under reports whether bin (symlinks resolved when it exists) lives in
// prefix, so that Homebrew's supervisord is the one being started.
func under(bin, prefix string) bool {
	if real, err := filepath.EvalSymlinks(bin); err == nil {
		bin = real
	}
	if real, err := filepath.EvalSymlinks(prefix); err == nil {
		prefix = real
	}
	return strings.HasPrefix(bin, prefix+"/")
}

func planStart(f MacFacts) (Plan, Guide) {
	if f.Supervisord == "" || f.D.Transport == nil || f.D.NoDaemon {
		return Plan{}, "" // nothing to run, nothing to reach, or launchd's to run
	}
	if g := blocked(f); g != "" {
		return Plan{}, g
	}
	if f.Check != "" {
		return Plan{}, GuideConfig
	}
	if len(f.Alive) > 1 {
		return Plan{}, GuideAliveOther // which one is right is the person's to say
	}
	if len(f.Alive) == 1 && f.Unchecked != "" {
		return Plan{}, GuideUnchecked
	}
	shown, brew := StartCommand(f.D, f.Supervisord, f.Brews)
	p := Plan{ID: Start, Title: "Start supervisord", Button: "Start supervisord", Left: f.Left, Meta: "No password needed."}
	var cmds []string

	start := startOnce{Conf: f.D.ConfigPath, Cmd: Cmd{Path: f.Supervisord, Args: []string{"-c", f.D.ConfigPath}, Timeout: startTimeout, Dir: f.Work}}
	last := Step{Title: "Start it as you", Detail: shown}
	if brew != nil {
		verb := "start"
		if f.Loaded {
			verb = "restart" // launchd has the job, but nothing runs: it keeps failing
		}
		start.Cmd, last = brewServices(*brew, verb), Step{Title: startStep}
		shown = "brew services " + verb + " supervisor"
	}
	if len(f.Alive) == 1 {
		a := f.Alive[0]
		p.Title, p.Button = "Start supervisord again", "Start it again"
		p.add(Step{Title: "Stop the one that can’t be reached", Detail: "It still runs your programs, but its socket is gone. They stop properly first."}, stopOwn{PID: a.PID, Started: f.Started})
		cmds = append(cmds, "kill "+itoa(a.PID)+"   # and wait until it has ended")
		if brew != nil && f.Loaded {
			// launchd starts its job again. Never `brew services restart`: it
			// gives supervisord five seconds and then leaves its programs alone.
			start.Wait, start.Cmd, shown = launchdWait, brewServices(*brew, "start"), "brew services start supervisor   # unless it came back by itself"
		} else if f.Job {
			start.Wait = launchdWait
			shown += "   # unless it came back by itself"
		}
	}
	if len(f.Aside) > 0 {
		p.add(Step{Title: "Move old log files aside", Detail: "They belong to somebody else, from when supervisord was started with sudo. They’re kept, under a new name."}, moveAside{f.Aside})
		for _, a := range f.Aside {
			cmds = append(cmds, "mv "+shellQuote(a)+" "+shellQuote(asideName(a)))
		}
	}
	if canCreateFolder(f) {
		p.add(Step{Title: folderStep, Detail: f.IncludeDir}, makeDir{f.IncludeDir})
		cmds = append(cmds, "mkdir -p "+shellQuote(f.IncludeDir))
	}
	p.add(last, start)
	p.Commands = strings.Join(append(cmds, shown), "\n")
	return p.seal(), ""
}

// CanCreate reports whether this user could create dir: the nearest folder
// above it that exists is writable.
func CanCreate(dir string) bool {
	if !filepath.IsAbs(dir) {
		return false
	}
	for d := filepath.Dir(filepath.Clean(dir)); ; d = filepath.Dir(d) {
		if fi, err := os.Stat(d); err == nil {
			return fi.IsDir() && platform.DirWritable(d)
		}
		if d == "/" {
			return false
		}
	}
}
