package fix

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/touhidurabir/visor/internal/config"
	"github.com/touhidurabir/visor/internal/doctor"
	"github.com/touhidurabir/visor/internal/procs"
	"github.com/touhidurabir/visor/internal/supervisor"
)

var arm = Brew{"/opt/homebrew", "/opt/homebrew/bin/brew"}

func stopped(change func(*MacFacts)) MacFacts {
	f := MacFacts{Situation: doctor.Down, Arm: true, Brew: arm, Brews: []Brew{arm}, BrewWritable: true, DevTools: true,
		Supervisord: "/opt/homebrew/Cellar/supervisor/4.3.0/bin/supervisord", Home: "/Users/penny",
		D:          config.Discovery{ConfigPath: "/opt/homebrew/etc/supervisord.conf", Transport: supervisor.UnixTransport{Path: "/opt/homebrew/var/run/supervisor.sock"}},
		IncludeDir: "/opt/homebrew/etc/supervisor.d"}
	if change != nil {
		change(&f)
	}
	return f
}

func missing(change func(*MacFacts)) MacFacts {
	f := MacFacts{Situation: doctor.NoSup, Arm: true, Brew: arm, BrewWritable: true, DevTools: true}
	if change != nil {
		change(&f)
	}
	return f
}

func titles(p Plan) string {
	var t []string
	for _, s := range p.Steps {
		t = append(t, s.Title)
	}
	return strings.Join(t, " | ")
}

func sup(uid int) procs.Supervisord { return procs.Supervisord{Proc: procs.Proc{PID: 77, UID: uid}} }

func TestPlanMacSetup(t *testing.T) {
	p, g := PlanMac(missing(nil))
	if g != "" || p.ID != Setup || p.Button != "Set up supervisord" || p.Badge != "" || len(p.Warnings) != 0 {
		t.Fatalf("%+v, %q", p, g)
	}
	if titles(p) != "Install it with Homebrew | Create the folder your programs go in | Start it, now and every time you log in" {
		t.Error(titles(p))
	}
	if p.Commands != "HOMEBREW_NO_AUTO_UPDATE=1 brew install supervisor\nmkdir -p /opt/homebrew/etc/supervisor.d\nbrew services start supervisor" {
		t.Error(p.Commands)
	}
	// No time limit on the install: an Intel Mac builds for an hour.
	if c := p.do[0].(command); c.Timeout != 0 || c.Path != arm.Bin {
		t.Errorf("%+v", c)
	}

	p, _ = PlanMac(missing(func(f *MacFacts) { f.Arm, f.Brew = false, Brew{"/usr/local", "/usr/local/bin/brew"} }))
	if p.Badge != "Intel Mac" || p.Button != "Set up anyway" || len(p.Warnings) != 1 || !strings.Contains(p.Warnings[0], "September 2027") || !strings.Contains(p.Commands, "/usr/local/etc/supervisor.d") {
		t.Errorf("Intel: %+v", p)
	}

	for want, change := range map[Guide]func(*MacFacts){
		GuideHomebrew:      func(f *MacFacts) { f.Brew.Bin = "" },
		GuideHomebrewIntel: func(f *MacFacts) { f.Arm, f.Brew.Bin = false, "" },
		GuideHomebrewOwner: func(f *MacFacts) { f.BrewWritable = false },
		GuideDevTools:      func(f *MacFacts) { f.Arm, f.DevTools = false, false },
		GuideAliveOther:    func(f *MacFacts) { f.Alive = []procs.Supervisord{sup(0)} },
		GuideLeftOther:     func(f *MacFacts) { f.Left = []procs.Left{{Program: "web"}} },
	} {
		if p, g := PlanMac(missing(change)); g != want || p.ID != "" {
			t.Errorf("want %q, got %q and %+v", want, g, p)
		}
	}
	if p, g := PlanMac(missing(func(f *MacFacts) { f.NoBrew = true })); g != "" || p.ID != "" {
		t.Errorf("not a Mac: %+v %q", p, g)
	}
}

func TestPlanMacStart(t *testing.T) {
	me := os.Getuid()
	cmd := func(p Plan) string {
		c := p.do[len(p.do)-1].(startOnce).Cmd
		return filepath.Base(c.Path) + " " + strings.Join(c.Args, " ")
	}

	p, g := PlanMac(stopped(nil))
	if g != "" || p.ID != Start || cmd(p) != "brew services start supervisor" || len(p.Steps) != 1 || p.Commands != "brew services start supervisor" {
		t.Errorf("Homebrew's config: %+v %q", p, g)
	}
	// launchd has the job, but nothing runs: it keeps failing.
	p, _ = PlanMac(stopped(func(f *MacFacts) { f.Loaded = true }))
	if cmd(p) != "brew services restart supervisor" {
		t.Error(cmd(p))
	}
	// Mine runs, but its socket is gone: never brew services restart, which
	// gives it five seconds and leaves slow programs running alone.
	for _, loaded := range []bool{true, false} {
		p, g = PlanMac(stopped(func(f *MacFacts) { f.Loaded, f.Alive, f.Started = loaded, []procs.Supervisord{sup(me)}, "then" }))
		if s, ok := p.do[0].(stopOwn); g != "" || !ok || s.PID != 77 || s.Started != "then" || strings.Contains(p.Commands+cmd(p), "restart") {
			t.Errorf("alive, loaded %v: %+v %q", loaded, p, g)
		}
		if waits := p.do[1].(startOnce).Wait > 0; waits != loaded {
			t.Errorf("loaded %v: waits for launchd: %v", loaded, waits)
		}
	}
	// Old log files and a missing folder come before the start.
	p, _ = PlanMac(stopped(func(f *MacFacts) {
		f.Aside, f.IncludeMissing, f.CanCreate = []string{"/opt/homebrew/var/log/supervisord.log"}, true, true
	}))
	if titles(p) != "Move old log files aside | Create the folder your programs go in | Start it, now and every time you log in" {
		t.Error(titles(p))
	}
	// Another config, or a supervisord that isn't Homebrew's: supervisord -c.
	p, _ = PlanMac(stopped(func(f *MacFacts) { f.D.ConfigPath = "/Users/penny/My Configs/supervisord.conf" }))
	if cmd(p) != "supervisord -c /Users/penny/My Configs/supervisord.conf" || p.Commands != "supervisord -c '/Users/penny/My Configs/supervisord.conf'" {
		t.Errorf("%s\n%s", cmd(p), p.Commands)
	}
	p, _ = PlanMac(stopped(func(f *MacFacts) { f.Supervisord = "/Users/penny/.venv/bin/supervisord" }))
	if cmd(p) != "supervisord -c /opt/homebrew/etc/supervisord.conf" {
		t.Error(cmd(p))
	}
	// A folder beside other system files is never created.
	p, _ = PlanMac(stopped(func(f *MacFacts) { f.IncludeDir, f.IncludeMissing, f.CanCreate = "/opt/homebrew/etc", true, true }))
	if len(p.Steps) != 1 {
		t.Error(titles(p))
	}
	// Mine left running: a start is offered, and they're named.
	p, g = PlanMac(stopped(func(f *MacFacts) { f.Left = []procs.Left{{Program: "web", Mine: true}} }))
	if g != "" || len(p.Left) != 1 {
		t.Errorf("%+v %q", p, g)
	}

	for want, change := range map[Guide]func(*MacFacts){
		GuideAliveOther: func(f *MacFacts) { f.Alive = []procs.Supervisord{sup(me + 1)} },
		GuideLeftOther:  func(f *MacFacts) { f.Left = []procs.Left{{Program: "web"}} },
		GuideConfig:     func(f *MacFacts) { f.Check = noCommand },
	} {
		if p, g := PlanMac(stopped(change)); g != want || p.ID != "" {
			t.Errorf("want %q, got %q and %+v", want, g, p)
		}
	}
	for name, change := range map[string]func(*MacFacts){
		"keeps it in the foreground": func(f *MacFacts) { f.D.NoDaemon = true },
		"nothing to reach":           func(f *MacFacts) { f.D.Transport = nil },
		"no supervisord":             func(f *MacFacts) { f.Supervisord = "" },
	} {
		if p, g := PlanMac(stopped(change)); g != "" || p.ID != "" {
			t.Errorf("%s: %+v %q", name, p, g)
		}
	}
}

func TestPlanMacFolder(t *testing.T) {
	f := stopped(func(f *MacFacts) { f.Situation, f.IncludeMissing, f.CanCreate = doctor.NotWritable, true, true })
	if p, _ := PlanMac(f); p.ID != Folder || p.Commands != "mkdir -p /opt/homebrew/etc/supervisor.d" {
		t.Errorf("%+v", p)
	}
	f.CanCreate = false
	if p, _ := PlanMac(f); p.ID != "" {
		t.Errorf("not mine to create: %+v", p)
	}
	f.CanCreate, f.IncludeDir = true, "/etc"
	if p, _ := PlanMac(f); p.ID != "" {
		t.Errorf("a system folder: %+v", p)
	}
}

func TestPlanKey(t *testing.T) {
	key := func(change func(*MacFacts)) string { p, _ := PlanMac(stopped(change)); return p.Key }
	base := key(nil)
	if base == "" || base != key(nil) {
		t.Fatal("the same facts must give the same key")
	}
	me := os.Getuid()
	for name, change := range map[string]func(*MacFacts){
		"another command": func(f *MacFacts) { f.Loaded = true },
		"another path":    func(f *MacFacts) { f.Brews = []Brew{{"/opt/homebrew", "/evil/brew"}} },
		"a leftover":      func(f *MacFacts) { f.Left = []procs.Left{{Proc: procs.Proc{PID: 5, Command: "x"}, Mine: true}} },
		"one alive":       func(f *MacFacts) { f.Alive, f.Started = []procs.Supervisord{sup(me)}, "a" },
	} {
		if key(change) == base {
			t.Errorf("%s: the key is the same", name)
		}
	}
	alive := func(started string) string {
		return key(func(f *MacFacts) { f.Alive, f.Started = []procs.Supervisord{sup(me)}, started })
	}
	if alive("a") == alive("b") {
		t.Error("another process with the same number has the same key")
	}
}

func TestAside(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root can write everything")
	}
	dir := t.TempDir()
	body := "[program:web]\ncommand=x\nnumprocs=2\nprocess_name=%(process_num)d\nstdout_logfile=" + dir + "/web_%(process_num)d.log\nstderr_logfile=NONE\n"
	for name, mode := range map[string]os.FileMode{"s.log": 0o400, "s.pid": 0o600, "web_1.log": 0o400} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, mode); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "web.ini"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	d := config.Discovery{LogFile: dir + "/s.log", PidFile: dir + "/s.pid", IncludeGlobs: []string{dir + "/*.ini"}}
	inv, err := config.LoadInventory(d)
	if err != nil {
		t.Fatal(err)
	}
	if got := Aside(d, inv); strings.Join(got, " ") != dir+"/s.log "+dir+"/web_1.log" {
		t.Errorf("%v", got)
	}
	// In a folder that isn't this user's there is nothing to move.
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	if got := Aside(d, inv); len(got) != 0 {
		t.Errorf("%v", got)
	}
}

func TestCanCreate(t *testing.T) {
	dir := t.TempDir()
	if !CanCreate(dir+"/a/b") || CanCreate("a/b") {
		t.Error("below my folder, yes; a relative path, no")
	}
	if os.Getuid() != 0 && CanCreate("/usr/nope/x") {
		t.Error("/usr isn't mine")
	}
}
