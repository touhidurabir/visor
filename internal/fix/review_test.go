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
	"github.com/touhidurabir/visor/internal/doctor"
	"github.com/touhidurabir/visor/internal/procs"
	"github.com/touhidurabir/visor/internal/supervisor"
)

// Nothing that runs is stopped when nobody could say whether it comes back.
func TestUncheckedConfigStopsNothing(t *testing.T) {
	why := "a config uses something"
	if p, g := PlanMac(stopped(func(f *MacFacts) {
		f.Alive, f.Started, f.Unchecked = []procs.Supervisord{sup(os.Getuid())}, "then", why
	})); p.ID != "" || g != GuideUnchecked {
		t.Errorf("start again: %q %+v", g, p)
	}
	if p, g := PlanMac(stopped(func(f *MacFacts) { f.Unchecked = why })); p.ID != Start || g != "" {
		t.Errorf("one that is stopped may be started: %q", g)
	}
	f := rootFacts(t, "")
	f.Unchecked = why
	if p, no := PlanTakeover(f); p.ID != "" || !strings.Contains(string(no), why) {
		t.Errorf("takeover: %q", no)
	}
	if p, no := PlanOpenSocket(f); p.ID != "" || !strings.Contains(string(no), why) {
		t.Errorf("open: %q", no)
	}
	if p, g := PlanLinux(linux(doctor.Denied, func(f *LinuxFacts) { f.Unchecked = why })); p.ID != "" || g != GuideUnchecked {
		t.Errorf("Linux: %q %+v", g, p)
	}
	f = rootFacts(t, "")
	f.Label, f.LabelUnknown = "", true
	if p, no := PlanTakeover(f); p.ID != "" || no == "" {
		t.Errorf("a service nobody could ask about: %+v", p)
	}
}

func TestCheckConfigWorksWhereSupervisordDoes(t *testing.T) {
	bin := realSupervisord(t)
	work := t.TempDir()
	if err := os.Mkdir(work+"/logs", 0o700); err != nil {
		t.Fatal(err)
	}
	conf, _ := testConf(t, "[program:a]\ncommand=/bin/cat\nstdout_logfile=logs/a.log\n")
	if out, ok, ran := CheckConfig(context.Background(), bin, conf, work); !ok || !ran {
		t.Errorf("the folder is there: %s", out)
	}
	if out, ok, ran := CheckConfig(context.Background(), bin, conf, t.TempDir()); ok || !ran {
		t.Errorf("no such folder there: %s", out)
	}
	if os.Getuid() == 0 {
		return
	}
	// A folder this user can't look into isn't a missing one.
	if err := os.MkdirAll(work+"/shut/logs", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(work+"/shut", 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(work+"/shut", 0o700) })
	conf, _ = testConf(t, "[program:a]\ncommand=/bin/cat\nstdout_logfile="+work+"/shut/logs/a.log\n")
	out, _, ran := CheckConfig(context.Background(), bin, conf, work)
	if ran || !strings.Contains(WhyUnchecked(out), "can’t look into") {
		t.Errorf("ran %v: %s", ran, out)
	}
}

// A supervisord hands its folder to programs without directory=.
func TestStartedInItsFolder(t *testing.T) {
	bin := realSupervisord(t)
	work := t.TempDir()
	conf, _ := testConf(t, "[program:a]\ncommand=/bin/sh worker.sh\n")
	for p, body := range map[string]string{work + "/worker.sh": "touch ran; while :; do sleep 0.2; done\n"} {
		if err := os.WriteFile(p, []byte(body), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	d, err := config.Resolve(conf)
	if err != nil {
		t.Fatal(err)
	}
	p, g := PlanMac(MacFacts{Situation: doctor.Down, NoBrew: true, Supervisord: bin, D: d, Work: work})
	if g != "" || p.ID != Start {
		t.Fatalf("%q", g)
	}
	t.Cleanup(func() {
		ps, _ := procs.List(context.Background())
		for _, s := range procs.Using(ps, conf, procs.Cwd) {
			_ = syscall.Kill(s.PID, syscall.SIGTERM)
		}
	})
	if r := Run(context.Background(), p, Env{}, func(Progress) {}); r.Err != nil {
		t.Fatal(r)
	}
	for range 100 {
		if _, err := os.Stat(work + "/ran"); err == nil {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Error("its program wasn't found")
}

func TestCancelledBeforeItBeganAsksNobody(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	a := &standIn{do: func(admin.Op) (admin.Result, error) { return admin.Result{}, nil }}
	p, _ := PlanLinux(linux(doctor.NoSup, nil))
	if r := Run(ctx, p, Env{Admin: a}, func(Progress) {}); !errors.Is(r.Err, context.Canceled) || len(a.calls) != 0 {
		t.Errorf("%+v, asked %v", r, a.calls)
	}
}

// supervisord on its way back with the change isn't given the old file.
func TestSlowIsNotUndone(t *testing.T) {
	f := rootFacts(t, "")
	p, no := PlanOpenSocket(f)
	if no != "" {
		t.Fatal(no)
	}
	a := &standIn{do: func(admin.Op) (admin.Result, error) { return admin.Result{Code: admin.CodeSlow}, nil }}
	r := Run(context.Background(), p, Env{Admin: a, Backups: apply.Backups{Dir: t.TempDir()}}, func(Progress) {})
	if now, _ := os.ReadFile(f.D.ConfigPath); r.Err == nil || r.Undone || string(now) != p.After {
		t.Errorf("%+v", r)
	}
}

// supervisord stops one group after the other.
func TestStopTimeAddsTheGroupsUp(t *testing.T) {
	f := rootFacts(t, "[program:a]\ncommand=x\nstopwaitsecs=30\n[program:b]\ncommand=x\n[program:c]\ncommand=x\nstopwaitsecs=5\n[program:d]\ncommand=x\nstopwaitsecs=20\n[group:g]\nprograms=c,d\n")
	if got := StopTime(f.Inv); got != (30+10+20+10)*time.Second {
		t.Errorf("%s", got)
	}
}

// "Put it back" restarts supervisord too, so it is checked too.
func TestUndoConfChecksFirst(t *testing.T) {
	i, f := running(t)
	if err := os.WriteFile(filepath.Join(i.Dir(), "conf.d", "bad.ini"), []byte("[program:bad]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	before := string(f.Content)
	after := before + "\n; changed\n"
	if err := os.WriteFile(i.ConfigPath(), []byte(after), 0o600); err != nil {
		t.Fatal(err)
	}
	r := Run(context.Background(), PlanUndoConf(i.ConfigPath(), before, after, f.D.Transport, f.Supervisord, i.Dir()), Env{Backups: apply.Backups{Dir: t.TempDir()}, Check: CheckConfig}, func(Progress) {})
	if !errors.Is(r.Err, ErrConfigRefused) {
		t.Fatalf("%+v", r)
	}
	if _, err := i.Client().GetState(context.Background()); err != nil {
		t.Errorf("supervisord was stopped: %v", err)
	}
}

func TestSetupWithAConfigOfTheirOwn(t *testing.T) {
	own := func(f *MacFacts) {
		f.D.ConfigPath, f.Chosen = "/Users/penny/app/supervisord.conf", true
		f.D.Transport = supervisor.UnixTransport{Path: "/Users/penny/app/s.sock"}
	}
	p, _ := PlanMac(missing(own))
	if len(p.Steps) != 2 || p.do[1].(startOnce).Conf != "/Users/penny/app/supervisord.conf" || strings.Contains(p.Commands, "brew services") {
		t.Errorf("%+v", p)
	}
}

func TestDetailsHaveNoArguments(t *testing.T) {
	if got := programOf("/x/worker --token s3cret"); got != "/x/worker …" {
		t.Error(got)
	}
	if got := oneLine("/a\nrm -rf ~"); strings.Contains(got, "\n") {
		t.Error(got)
	}
}

// An old config Visor only found isn't what Homebrew's supervisord runs.
func TestSetupStartsNoConfigNobodyChose(t *testing.T) {
	p, _ := PlanMac(missing(func(f *MacFacts) { f.D.ConfigPath = "/usr/local/etc/supervisord.conf" }))
	if last := p.do[len(p.do)-1].(startOnce); last.Conf != "/opt/homebrew/etc/supervisord.conf" || !strings.Contains(p.Commands, "brew services start") {
		t.Errorf("%+v", p)
	}
	// One that stays in the foreground would end with the fix.
	if p, g := PlanMac(missing(func(f *MacFacts) {
		f.D.ConfigPath, f.Chosen, f.D.NoDaemon = "/Users/penny/app/supervisord.conf", true, true
		f.D.Transport = supervisor.UnixTransport{Path: "/x.sock"}
	})); p.ID != "" || g != "" {
		t.Errorf("nodaemon: %q %+v", g, p)
	}
}

// One that only has the same file name may be another project's.
func TestGuessedSupervisordIsNeverStopped(t *testing.T) {
	guess := sup(os.Getuid())
	guess.Guess = true
	if p, g := PlanMac(stopped(func(f *MacFacts) { f.Alive, f.Started = []procs.Supervisord{guess}, "then" })); p.ID != "" || g != GuideAliveOther {
		t.Errorf("%q %+v", g, p)
	}
	f := rootFacts(t, "")
	f.Alive[0].Guess = true
	if p, no := PlanTakeover(f); p.ID != "" || no == "" {
		t.Errorf("takeover: %+v", p)
	}
	if p, no := PlanOpenSocket(f); p.ID != "" || no == "" {
		t.Errorf("open: %+v", p)
	}
}

// Visor's environment isn't the service's: what only Visor knows proves
// nothing.
func TestCheckConfigInTheServicesEnvironment(t *testing.T) {
	bin := realSupervisord(t)
	t.Setenv("VISOR_ONLY", "x")
	conf, dir := testConf(t, "[program:a]\ncommand=/bin/echo %(ENV_VISOR_ONLY)s\n")
	_ = dir
	if out, ok, ran := CheckConfig(context.Background(), bin, conf, "/"); !ok || !ran {
		t.Fatalf("with Visor's own: %s", out)
	}
	for name, env := range map[string][]string{"service": ServiceEnv(), "login": LoginEnv()} {
		if _, ok, ran := CheckConfig(context.Background(), bin, conf, "/", env...); ok || ran {
			t.Errorf("%s: ok %v, ran %v", name, ok, ran)
		}
	}
	t.Setenv("HOME", "/Users/penny")
	conf, _ = testConf(t, "[program:a]\ncommand=/bin/echo %(ENV_HOME)s\n")
	if out, ok, _ := CheckConfig(context.Background(), bin, conf, "/", LoginEnv()...); !ok {
		t.Errorf("launchd gives a person's job HOME: %s", out)
	}
	if _, _, ran := CheckConfig(context.Background(), bin, conf, "/", ServiceEnv()...); ran {
		t.Error("the system's service has no HOME")
	}
}

// The script refuses a config that isn't root's alone, so nobody is asked
// for a password first.
func TestLinuxStartOnlyWithRootsConfig(t *testing.T) {
	if p, g := PlanLinux(linux(doctor.Down, func(f *LinuxFacts) { f.Closed = true })); p.ID != Start {
		t.Fatalf("%q %+v", g, p)
	}
	if p, _ := PlanLinux(linux(doctor.Down, func(f *LinuxFacts) { f.Closed = false })); p.ID != "" {
		t.Errorf("%+v", p)
	}
}
