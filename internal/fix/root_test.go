package fix

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/touhidurabir/visor/internal/admin"
	"github.com/touhidurabir/visor/internal/apply"
	"github.com/touhidurabir/visor/internal/config"
	"github.com/touhidurabir/visor/internal/procs"
	"github.com/touhidurabir/visor/internal/supervisor"
	"github.com/touhidurabir/visor/internal/supervisor/supervisortest"
)

const job = "homebrew.mxcl.supervisor"

// standIn is an administrator who does what a test says. Tests never raise
// the real window.
type standIn struct {
	do    func(admin.Op) (admin.Result, error)
	calls []string
}

func (s *standIn) Run(_ context.Context, o admin.Op, _ func(string)) (admin.Result, error) {
	s.calls = append(s.calls, o.Name())
	return s.do(o)
}

// rootFacts describes a supervisord in folders of the tester's, as if root
// had started it.
func rootFacts(t *testing.T, program string) RootFacts {
	t.Helper()
	conf, _ := testConf(t, program)
	d, err := config.Resolve(conf)
	if err != nil {
		t.Fatal(err)
	}
	inv, _ := config.LoadInventory(d)
	content, _ := os.ReadFile(conf)
	return RootFacts{D: d, Inv: inv, Content: content, Supervisord: "/opt/homebrew/bin/supervisord", User: "penny", UID: os.Getuid(),
		Alive: []procs.Supervisord{{Proc: procs.Proc{PID: 77}}}, Started: "Mon Dec 7 18:20:01 2026", Label: job}
}

func rewrite(t *testing.T, f *RootFacts, from, to string) {
	t.Helper()
	f.Content = []byte(strings.Replace(string(f.Content), from, to, 1))
	if err := os.WriteFile(f.D.ConfigPath, f.Content, 0o600); err != nil {
		t.Fatal(err)
	}
	d, err := config.Resolve(f.D.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	f.D = d
}

func TestPlanTakeover(t *testing.T) {
	const programs = "[program:web-proxy]\ncommand=nginx\nuser=www\n[program:api]\ncommand=node x.js --port=80\nstopwaitsecs=120\n[program:ok]\ncommand=node y.js --port 8080\nnumprocs=2\nprocess_name=%(process_num)d\n"
	for _, label := range []string{job, "sh.brew.supervisor", ""} {
		f := rootFacts(t, programs)
		f.Label = label
		p, no := PlanTakeover(f)
		if no != "" || p.Button != "Run it as me" || !p.Steps[0].Admin || p.Steps[1].Admin || p.Steps[2].Admin {
			t.Fatalf("%q: %q %+v", label, no, p)
		}
		w := strings.Join(p.Warnings, " ")
		for _, want := range []string{"Your 4 programs stop for a moment.", "“web-proxy” runs as another user, so it won’t start afterwards.", "“api” uses port 80", "“api” can take long to stop"} {
			if !strings.Contains(w, want) {
				t.Errorf("no %q in %q", want, w)
			}
		}
		if strings.Contains(w, "8080") || strings.Contains(w, "“ok”") {
			t.Errorf("%q", w)
		}
		if !strings.Contains(p.Commands, "stop all") || strings.Contains(p.Commands, "launchctl bootout") != (label != "") {
			t.Errorf("%q: %s", label, p.Commands)
		}
	}
}

func TestTakeoverRefusedFirst(t *testing.T) {
	for name, c := range map[string]struct {
		change func(*testing.T, *RootFacts)
		says   string
	}{
		"somebody's job":   {func(_ *testing.T, f *RootFacts) { f.Label = "com.example.supervisor" }, "com.example.supervisor"},
		"a config mistake": {func(_ *testing.T, f *RootFacts) { f.Check = noCommand }, "mistake"},
		"not installed":    {func(_ *testing.T, f *RootFacts) { f.Supervisord = "" }, "installed"},
		"runs as another":  {func(t *testing.T, f *RootFacts) { rewrite(t, f, "[supervisord]", "[supervisord]\nuser=www") }, "user="},
		"chown": {func(t *testing.T, f *RootFacts) {
			rewrite(t, f, "[unix_http_server]", "[unix_http_server]\nchown=root")
		}, "chown="},
		"log elsewhere": {func(_ *testing.T, f *RootFacts) { f.D.LogFile = "/usr/nope/s.log" }, "/usr/nope"},
		"child logs":    {func(t *testing.T, f *RootFacts) { rewrite(t, f, "childlogdir=", "childlogdir=/usr/nope;") }, "/usr/nope"},
		"foreground":    {func(_ *testing.T, f *RootFacts) { f.D.NoDaemon = true }, "nodaemon"},
		"a password": {func(t *testing.T, f *RootFacts) {
			rewrite(t, f, "[unix_http_server]", "[unix_http_server]\nusername=a\npassword=b")
		}, "username and password"},
		"two run":            {func(_ *testing.T, f *RootFacts) { f.Alive = append(f.Alive, f.Alive[0]) }, "More than one"},
		"none found":         {func(_ *testing.T, f *RootFacts) { f.Alive = nil }, "can’t find"},
		"another user's one": {func(_ *testing.T, f *RootFacts) { f.Alive[0].UID = 4242 }, "4242"},
	} {
		t.Run(name, func(t *testing.T) {
			f := rootFacts(t, "")
			c.change(t, &f)
			p, no := PlanTakeover(f)
			if p.ID != "" || !strings.Contains(string(no), c.says) {
				t.Errorf("%q %+v", no, p)
			}
		})
	}
}

// running is a real supervisord and the facts about it, as if it were root's.
func running(t *testing.T, progs ...supervisortest.Program) (*supervisortest.Instance, RootFacts) {
	t.Helper()
	i := supervisortest.Start(t, progs...)
	for _, p := range progs {
		i.WaitFor(t, p.Name, supervisor.StateRunning)
	}
	d, err := config.Resolve(i.ConfigPath())
	if err != nil {
		t.Fatal(err)
	}
	inv, _ := config.LoadInventory(d)
	content, _ := os.ReadFile(i.ConfigPath())
	ps, _ := procs.List(context.Background())
	f := RootFacts{D: d, Inv: inv, Content: content, Supervisord: realSupervisord(t), User: "nobody-here", UID: os.Getuid(),
		Alive: procs.Using(ps, i.ConfigPath(), procs.Cwd), Label: job, Root: os.Getuid()}
	if len(f.Alive) != 1 {
		t.Fatalf("%+v", f.Alive)
	}
	f.Started, _ = procs.StartTime(context.Background(), f.Alive[0].PID)
	return i, f
}

func TestTakeoverStartsNothingWhenSomethingIsLeft(t *testing.T) {
	_, prog := writeSlow(t, "1")
	_, f := running(t, prog)
	f.D.NoDaemon = false // the test's own, to have its pid
	p, no := PlanTakeover(f)
	if no != "" {
		t.Fatal(no)
	}
	a := &standIn{do: func(admin.Op) (admin.Result, error) { return admin.Result{}, nil }} // says it worked, did nothing
	r := Run(context.Background(), p, Env{Admin: a}, func(Progress) {})
	if !errors.Is(r.Err, ErrStillThere) || !strings.Contains(r.Output, "process ") {
		t.Errorf("%+v", r)
	}
}

func TestTakeoverDismissedChangesNothing(t *testing.T) {
	i, f := running(t)
	f.D.NoDaemon = false
	p, _ := PlanTakeover(f)
	a := &standIn{do: func(admin.Op) (admin.Result, error) { return admin.Result{}, admin.ErrDismissed }}
	r := Run(context.Background(), p, Env{Admin: a}, func(Progress) {})
	if !errors.Is(r.Err, admin.ErrDismissed) {
		t.Fatalf("%+v", r)
	}
	if _, err := i.Client().GetState(context.Background()); err != nil {
		t.Error(err)
	}
	e := Explain(Failure{Fix: Takeover, Err: r.Err, Commands: p.Commands})
	if e.Title != "Nothing was changed" || !strings.Contains(e.What, "password window was closed") || e.Commands != p.Commands {
		t.Errorf("%+v", e)
	}
}

// The whole way: the administrator's half stops it, the person's starts it.
func TestTakeover(t *testing.T) {
	dir, prog := writeSlow(t, "1")
	i, f := running(t, prog)
	// supervisortest keeps it in the foreground; the person's own becomes a daemon.
	body := strings.Replace(string(f.Content), "nodaemon=true", "", 1)
	if err := os.WriteFile(i.ConfigPath(), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	f.Content, f.D.NoDaemon = []byte(body), false
	if err := os.Chmod(i.Dir()+"/supervisord.log", 0o400); err != nil { // root's, to this user
		t.Fatal(err)
	}
	p, no := PlanTakeover(f)
	if no != "" {
		t.Fatal(no)
	}
	a := &standIn{do: func(admin.Op) (admin.Result, error) {
		_ = syscall.Kill(f.Alive[0].PID, syscall.SIGTERM)
		return admin.Result{}, nil
	}}
	r := Run(context.Background(), p, Env{Admin: a}, func(Progress) {})
	if r.Err != nil {
		t.Fatalf("%+v", r)
	}
	var mine []procs.Supervisord
	t.Cleanup(func() {
		for _, m := range mine {
			_ = syscall.Kill(m.PID, syscall.SIGTERM)
		}
		time.Sleep(2 * time.Second)
	})
	for range 100 {
		ps, _ := procs.List(context.Background())
		if mine = procs.Using(ps, i.ConfigPath(), procs.Cwd); len(mine) == 1 && mine[0].PID != f.Alive[0].PID {
			n := 0
			for _, p := range ps {
				if strings.Contains(p.Command, dir) {
					n++
				}
			}
			if n == 1 {
				break
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	if len(mine) != 1 || mine[0].PID == f.Alive[0].PID {
		t.Fatalf("%+v", mine)
	}
	if old, _ := filepath.Glob(i.Dir() + "/supervisord.log.root-*"); len(old) != 1 {
		t.Errorf("the old log: %v", old)
	}
}

func TestPlanOpenSocket(t *testing.T) {
	f := rootFacts(t, "[program:a]\ncommand=/bin/cat\n")
	p, no := PlanOpenSocket(f)
	if no != "" || p.File != f.D.ConfigPath || !strings.Contains(p.After, "chown=penny") || p.Before != string(f.Content) || !strings.Contains(p.Commands, "\nchown=penny\n") {
		t.Fatalf("%q %+v", no, p)
	}
	if !strings.Contains(p.Warnings[0], "act as the administrator") || !p.Steps[2].Admin || p.Steps[1].Admin {
		t.Errorf("%+v", p)
	}
	for name, c := range map[string]struct {
		change func(*testing.T, *RootFacts)
		says   string
	}{
		"started by hand": {func(_ *testing.T, f *RootFacts) { f.Label = "" }, "by hand"},
		"shared already": {func(t *testing.T, f *RootFacts) {
			rewrite(t, f, "[unix_http_server]", "[unix_http_server]\nchmod=0770")
		}, "already opens"},
		"a mistake": {func(_ *testing.T, f *RootFacts) { f.Check = noCommand }, "mistake"},
		"not mine": {func(t *testing.T, f *RootFacts) {
			if err := os.Chmod(filepath.Dir(f.D.ConfigPath), 0o500); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(filepath.Dir(f.D.ConfigPath), 0o700) })
		}, "isn’t yours"},
	} {
		f := rootFacts(t, "")
		c.change(t, &f)
		if p, no := PlanOpenSocket(f); p.ID != "" || !strings.Contains(string(no), c.says) {
			t.Errorf("%s: %q %+v", name, no, p)
		}
	}
}

func TestOpenSocket(t *testing.T) {
	_, prog := writeSlow(t, "1")
	i, f := running(t, prog)
	plan, no := PlanOpenSocket(f)
	if no != "" {
		t.Fatal(no)
	}
	if !strings.Contains(plan.After, "chown="+itoa(f.UID)) && !strings.Contains(plan.After, "chown=nobody-here") {
		t.Fatal(plan.After)
	}
	backups := apply.Backups{Dir: t.TempDir()}
	read := func() string { b, _ := os.ReadFile(i.ConfigPath()); return string(b) }

	// Each way it can go wrong leaves the file byte for byte as it was.
	for name, do := range map[string]func(admin.Op) (admin.Result, error){
		"dismissed":      func(admin.Op) (admin.Result, error) { return admin.Result{}, admin.ErrDismissed },
		"never back":     func(admin.Op) (admin.Result, error) { return admin.Result{Code: admin.CodeGone}, nil },
		"another by now": func(admin.Op) (admin.Result, error) { return admin.Result{Code: admin.CodeOther}, nil },
	} {
		seen := ""
		a := &standIn{do: func(o admin.Op) (admin.Result, error) { seen = read(); return do(o) }}
		r := Run(context.Background(), plan, Env{Admin: a, Backups: backups}, func(Progress) {})
		if r.Err == nil || !r.Undone || seen != plan.After || read() != plan.Before {
			t.Errorf("%s: %+v", name, r)
		}
	}
	if e := Explain(Failure{Fix: OpenSocket, Err: admin.ErrDismissed, Undone: true}); strings.Contains(e.What, "put the old") {
		t.Errorf("says it did nothing and that it took something back: %s", e.What)
	}
	if e := Explain(Failure{Fix: OpenSocket, Err: AdminError{"restart", admin.CodeGone}, Undone: true}); !strings.Contains(e.What, "put the old supervisord.conf back") {
		t.Errorf("%+v", e)
	}

	// The file changed after the person looked: nobody is asked.
	if err := os.WriteFile(i.ConfigPath(), []byte(plan.Before+"; a note\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	a := &standIn{do: func(admin.Op) (admin.Result, error) { return admin.Result{}, nil }}
	if r := Run(context.Background(), plan, Env{Admin: a, Backups: backups}, func(Progress) {}); !errors.Is(r.Err, apply.ErrChangedOnDisk) || len(a.calls) != 0 {
		t.Errorf("%+v %v", r, a.calls)
	}
	if err := os.WriteFile(i.ConfigPath(), []byte(plan.Before), 0o600); err != nil {
		t.Fatal(err)
	}

	// supervisord's parser refuses the change: nobody is asked either.
	if r := Run(context.Background(), plan, Env{Admin: a, Backups: backups, Check: func(context.Context, string, string, string, ...string) (string, bool, bool) {
		return noCommand, false, true
	}}, func(Progress) {}); !errors.Is(r.Err, ErrConfigRefused) || len(a.calls) != 0 || read() != plan.Before {
		t.Errorf("%+v %v", r, a.calls)
	}
	if left, _ := filepath.Glob(i.Dir() + "/.visor-check-*"); len(left) != 0 {
		t.Errorf("left %v", left)
	}

	if r := Run(context.Background(), plan, Env{Admin: a, Backups: backups}, func(Progress) {}); r.Err != nil || read() != plan.After {
		t.Errorf("%+v", r)
	}
	if kept, _ := backups.List(i.ConfigPath()); len(kept) == 0 {
		t.Error("no backup of the old file")
	}
}

func TestUndoConf(t *testing.T) {
	i, f := running(t)
	before := string(f.Content)
	after := before + "\n; changed\n"
	if err := os.WriteFile(i.ConfigPath(), []byte(after), 0o600); err != nil {
		t.Fatal(err)
	}
	r := Run(context.Background(), PlanUndoConf(i.ConfigPath(), before, after, f.D.Transport, f.Supervisord, i.Dir()), Env{Backups: apply.Backups{Dir: t.TempDir()}}, func(Progress) {})
	if b, _ := os.ReadFile(i.ConfigPath()); r.Err != nil || string(b) != before {
		t.Errorf("%+v", r)
	}
}

func TestOwnFolder(t *testing.T) {
	if !RenamesClosed() {
		t.Skip("this system doesn't rename such a folder, and Doctor doesn't offer it")
	}
	parent := t.TempDir()
	dir := filepath.Join(parent, "supervisor.d")
	if err := os.MkdirAll(dir+"/sub", 0o755); err != nil {
		t.Fatal(err)
	}
	for name, mode := range map[string]os.FileMode{"a.ini": 0o644, "secret.ini": 0o600, "sub/b": 0o640} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name), mode); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("a.ini", dir+"/link.ini"); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	p := PlanOwnFolder(dir, 2)
	for _, s := range p.Steps {
		if s.Admin {
			t.Error("it needs no password")
		}
	}
	if r := Run(context.Background(), p, Env{}, func(Progress) {}); r.Err != nil {
		t.Fatal(r)
	}
	for name, mode := range map[string]os.FileMode{"a.ini": 0o644, "secret.ini": 0o600, "sub/b": 0o640} {
		fi, err := os.Stat(filepath.Join(dir, name))
		b, _ := os.ReadFile(filepath.Join(dir, name))
		if err != nil || fi.Mode().Perm() != mode || string(b) != name {
			t.Errorf("%s: %v %v %q", name, err, fi, b)
		}
	}
	if to, _ := os.Readlink(dir + "/link.ini"); to != "a.ini" {
		t.Errorf("the link: %q", to)
	}
	if err := os.WriteFile(dir+"/new.ini", nil, 0o600); err != nil {
		t.Errorf("still not writable: %v", err)
	}
	old, _ := filepath.Glob(dir + ".root-*")
	if len(old) != 1 {
		t.Fatalf("the old folder: %v", old)
	}
	t.Cleanup(func() { _ = os.Chmod(old[0], 0o700) })
	if os.Getuid() == 0 {
		return
	}
	// A file that can't be read stops it before anything changes.
	if err := os.Chmod(dir+"/secret.ini", 0); err != nil {
		t.Fatal(err)
	}
	if r := Run(context.Background(), PlanOwnFolder(dir, 2), Env{}, func(Progress) {}); r.Err == nil || !strings.Contains(r.Err.Error(), "secret.ini") {
		t.Errorf("%+v", r)
	}
	if now, _ := os.ReadDir(parent); len(now) != 2 {
		t.Errorf("left behind: %v", now)
	}
}
