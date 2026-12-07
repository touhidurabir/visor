package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/touhidurabir/visor/internal/activity"
	"github.com/touhidurabir/visor/internal/doctor"
	"github.com/touhidurabir/visor/internal/fix"
	"github.com/touhidurabir/visor/internal/procs"
	"github.com/touhidurabir/visor/internal/supervisor"
	"github.com/touhidurabir/visor/internal/supervisor/supervisortest"
)

// quietHost is a computer with no Homebrew and no processes.
func quietHost() fixHost {
	return fixHost{
		mac: true, arm: true,
		brewAt:    func(string) string { return "" },
		devTools:  func() bool { return true },
		loaded:    func(context.Context) bool { return false },
		procs:     func(context.Context) ([]procs.Proc, error) { return nil, nil },
		renames:   fix.RenamesClosed,
		check:     func(context.Context, string, string, string, ...string) (string, bool, bool) { return "", true, true },
		systemJob: func(context.Context, int) (string, bool) { return "", true },
		userJob:   func(context.Context, int) (string, bool) { return "", true },
		unitKnown: func(context.Context, string) bool { return false },
		journal:   func(context.Context, string, time.Time) string { return "" },
		rootOnly:  func(string) error { return nil },
		canAsk:    func() bool { return false },
	}
}

// downConf is a config whose socket nobody listens on, with a log file.
func downConf(t *testing.T) (conf, logFile string) {
	t.Helper()
	dir := shortDir(t)
	conf = filepath.Join(dir, "supervisord.conf")
	logFile = filepath.Join(dir, "supervisord.log")
	writeFile(t, conf, "[unix_http_server]\nfile="+dir+"/dead.sock\n\n[supervisord]\nlogfile="+logFile+"\npidfile="+dir+"/s.pid\n\n[rpcinterface:supervisor]\nsupervisor.rpcinterface_factory = supervisor.rpcinterface:make_main_rpcinterface\n\n[include]\nfiles="+dir+"/conf.d/*.ini\n", 0o600)
	if err := os.Mkdir(filepath.Join(dir, "conf.d"), 0o700); err != nil {
		t.Fatal(err)
	}
	return conf, logFile
}

func writeFile(t *testing.T, path, body string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
}

// script makes find return a stand-in supervisord that runs body.
func script(t *testing.T, d *DoctorService, body string) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "supervisord")
	writeFile(t, bin, "#!/bin/sh\n"+body+"\n", 0o700)
	d.find = func() (string, string, error) { return bin, "4.2.5", nil }
	return bin
}

func onlyFix(t *testing.T, v DoctorView) fix.Plan {
	t.Helper()
	if len(v.Fixes) != 1 {
		t.Fatalf("fixes = %+v, situation %s, guide %+v, failure %+v", v.Fixes, v.Situation, v.Guide, v.Failure)
	}
	return v.Fixes[0]
}

func TestDoctorOffersToStartAStoppedSupervisord(t *testing.T) {
	conf, _ := downConf(t)
	d, _, _ := newDoctor(t, conf, "", nil)
	v := d.Run()
	if p := onlyFix(t, v); p.ID != fix.Start || p.Commands != "supervisord -c "+conf || p.Key == "" || v.StartCommand != p.Commands {
		t.Fatalf("%+v", v)
	}
}

func TestFixSaysWhyItDidNotStart(t *testing.T) {
	conf, logFile := downConf(t)
	writeFile(t, logFile, "INFO an old run, days ago\n", 0o600)
	d, _, _ := newDoctor(t, conf, "", nil)
	script(t, d, "echo 'CRIT another program is already listening on a port' >> "+logFile+"; echo 'For help, use x -h'; exit 2")
	v, err := d.Fix("start", onlyFix(t, d.Run()).Key)
	if err != nil {
		t.Fatal(err)
	}
	f := v.Failure
	if f == nil || f.Title != "Something else uses its socket or port" || f.Action != fix.Retry {
		t.Fatalf("failure = %+v", f)
	}
	if !strings.Contains(f.Details, "already listening") || !strings.Contains(f.Details, "For help") || strings.Contains(f.Details, "old run") {
		t.Errorf("details = %q, want this start's lines only", f.Details)
	}
}

// brew services start says yes and supervisord dies straight after: the
// reason comes from its own config check.
func TestFixStartDiesAtOnce(t *testing.T) {
	conf, _ := downConf(t)
	ini := filepath.Join(filepath.Dir(conf), "conf.d", "q.ini")
	d, _, _ := newDoctor(t, conf, "", nil)
	script(t, d, "echo '==> Successfully started `supervisor`'")
	key := onlyFix(t, d.Run()).Key
	d.fixes.check = func(context.Context, string, string, string, ...string) (string, bool, bool) {
		return "Error: program section program:q does not specify a command in section 'program:q' (file: '" + ini + "')", false, true
	}
	// It was fine when it was shown and isn't now: the plan is another one.
	if _, err := d.Fix("start", key); !errors.Is(err, ErrFixChanged) {
		t.Fatalf("err = %v", err)
	}
	v := d.Run()
	if v.Failure == nil || v.Failure.Action != fix.OpenConfig || v.Failure.Arg != ini || len(v.Fixes) != 0 {
		t.Fatalf("%+v", v.Failure)
	}

	// The check passes before the start and finds it after.
	calls := 0
	bad := d.fixes.check
	d.fixes.check = func(ctx context.Context, a, b, c string, env ...string) (string, bool, bool) {
		if calls++; calls <= 2 {
			return "", true, true
		}
		return bad(ctx, a, b, c, env...)
	}
	v, err := d.Fix("start", onlyFix(t, d.Run()).Key)
	if err != nil || v.Failure == nil || v.Failure.Arg != ini {
		t.Fatalf("%v %+v", err, v.Failure)
	}
}

func TestFixChangedPlan(t *testing.T) {
	conf, _ := downConf(t)
	d, _, _ := newDoctor(t, conf, "", nil)
	ran := filepath.Join(t.TempDir(), "ran")
	script(t, d, "touch "+ran)
	for _, c := range [][2]string{{"start", "another key"}, {"start", ""}, {"setup", onlyFix(t, d.Run()).Key}, {"", ""}} {
		if _, err := d.Fix(c[0], c[1]); !errors.Is(err, ErrFixChanged) {
			t.Errorf("Fix(%q) = %v", c, err)
		}
	}
	if _, err := os.Stat(ran); err == nil {
		t.Error("it ran")
	}
}

func TestFixOnlyOnce(t *testing.T) {
	conf, _ := downConf(t)
	d, _, _ := newDoctor(t, conf, "", nil)
	ran := filepath.Join(t.TempDir(), "ran")
	script(t, d, "echo x >> "+ran+"; sleep 1")
	key := onlyFix(t, d.Run()).Key
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := range errs {
		wg.Go(func() { _, errs[i] = d.Fix("start", key) })
	}
	wg.Wait()
	if b, _ := os.ReadFile(ran); string(b) != "x\n" {
		t.Errorf("ran %q", b)
	}
	if errors.Is(errs[0], ErrFixRunning) == errors.Is(errs[1], ErrFixRunning) {
		t.Errorf("%v", errs)
	}
}

func TestCancelFixAndRunning(t *testing.T) {
	conf, _ := downConf(t)
	d, _, _ := newDoctor(t, conf, "", nil)
	script(t, d, "echo working; while :; do sleep 0.1; done")
	var mu sync.Mutex
	var seen []fix.Progress
	d.emit = func(name string, data any) {
		if name == EventFix {
			if data.(fix.Progress).State == "end" && d.Running().Plan != nil {
				t.Error("a window that asks at the end still finds it running")
			}
			mu.Lock()
			seen = append(seen, data.(fix.Progress))
			mu.Unlock()
		}
	}
	if r := d.Running(); r.Plan != nil {
		t.Fatalf("%+v", r)
	}
	go func() {
		for range 200 {
			if r := d.Running(); strings.Contains(r.Output, "working") {
				if r.Plan == nil || r.Plan.ID != fix.Start || len(r.States) != 1 || r.States[0] != "run" {
					t.Errorf("Running = %+v", r)
				}
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		d.CancelFix()
	}()
	v, err := d.Fix("start", onlyFix(t, d.Run()).Key)
	if err != nil || v.Failure != nil || v.Situation != string(doctor.Down) {
		t.Fatalf("%v %+v", err, v)
	}
	if r := d.Running(); r.Plan != nil {
		t.Errorf("still running: %+v", r)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) < 3 || seen[0].State != "run" || seen[len(seen)-1].State != "failed" && seen[len(seen)-1].State != "end" {
		t.Errorf("events = %+v", seen)
	}
	d.CancelFix() // nothing runs: nothing happens
}

func TestForegroundConfigIsNotStartedByVisor(t *testing.T) {
	dir := shortDir(t)
	conf := filepath.Join(dir, "supervisord.conf")
	writeFile(t, conf, "[unix_http_server]\nfile="+dir+"/dead.sock\n\n[supervisord]\nnodaemon=true\n\n[include]\nfiles="+dir+"/*.ini\n", 0o600)
	d, _, _ := newDoctor(t, conf, "", nil)
	if v := d.Run(); len(v.Fixes) != 0 || !v.Foreground || v.StartCommand != "supervisord -c "+conf {
		t.Fatalf("view = %+v", v)
	}
}

// brewHost is a Homebrew in a folder of its own: `brew install` puts
// supervisord and a config there, and `brew services start` starts it.
func brewHost(t *testing.T) (d *DoctorService, rt *Runtime, prefix string) {
	t.Helper()
	real, err := exec.LookPath("supervisord")
	if err != nil || testing.Short() {
		t.Skip("needs supervisord")
	}
	prefix = shortDir(t)
	conf := filepath.Join(prefix, "etc", "supervisord.conf")
	body := fmt.Sprintf("[unix_http_server]\nfile=%[1]s/s.sock\n\n[supervisord]\nlogfile=%[1]s/s.log\npidfile=%[1]s/s.pid\nchildlogdir=%[1]s\n\n[rpcinterface:supervisor]\nsupervisor.rpcinterface_factory = supervisor.rpcinterface:make_main_rpcinterface\n\n[include]\nfiles=%[1]s/etc/supervisor.d/*.ini\n", prefix)
	writeFile(t, filepath.Join(prefix, "supervisord.conf.default"), body, 0o600)
	writeFile(t, filepath.Join(prefix, "bin", "brew"), fmt.Sprintf(`#!/bin/sh
echo "$*" >> %[1]s/calls
case "$1" in
install) mkdir -p %[1]s/etc; cp %[1]s/supervisord.conf.default %[3]s; printf '#!/bin/sh\nexec %[2]s "$@"\n' > %[1]s/bin/supervisord; chmod 700 %[1]s/bin/supervisord;;
services) %[2]s -c %[3]s; echo "==> Successfully started supervisor";;
esac
`, prefix, real, conf), 0o700)
	d, rt, _ = newDoctor(t, conf, "", nil)
	d.startWait = 10 * time.Second
	d.find = func() (string, string, error) {
		bin := filepath.Join(prefix, "bin", "supervisord")
		if _, err := os.Stat(bin); err != nil {
			return "", "", err
		}
		return bin, "4.2.5", nil
	}
	d.fixes.prefix = prefix
	d.fixes.brewAt = func(p string) string {
		if p == prefix {
			return filepath.Join(prefix, "bin", "brew")
		}
		return ""
	}
	d.fixes.procs = procs.List
	t.Cleanup(func() {
		ps, _ := procs.List(context.Background())
		for _, s := range procs.Using(ps, conf, procs.Cwd) {
			_ = syscall.Kill(s.PID, syscall.SIGTERM)
		}
	})
	return d, rt, prefix
}

func TestFixSetupThenReady(t *testing.T) {
	d, rt, prefix := brewHost(t)
	v := d.Run()
	p := onlyFix(t, v)
	if v.Situation != string(doctor.NoSup) || p.ID != fix.Setup {
		t.Fatalf("%+v", v)
	}
	if err := d.FinishRemote(); err != nil { // was used with remote servers only until now
		t.Fatal(err)
	}
	v, err := d.Fix("setup", p.Key)
	if err != nil || v.Failure != nil || v.Situation != string(doctor.Ready) {
		t.Fatalf("%v %+v %+v", err, v, v.Failure)
	}
	if b, _ := os.ReadFile(filepath.Join(prefix, "calls")); string(b) != "install supervisor\nservices start supervisor\n" {
		t.Errorf("brew was called with %q", b)
	}
	deadline := time.Now().Add(10 * time.Second)
	for rt.ConnErr() != nil && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if rt.ConnErr() != nil {
		t.Error("the dashboard didn't pick it up")
	}
	if rt.Settings().RemoteOnly {
		t.Error("this computer is set up, but Visor still leaves it alone")
	}
	for _, e := range rt.Activity(activity.Query{}).Events {
		if e.Group == "daemon" && !e.ByVisor {
			t.Errorf("recorded as made outside Visor: %+v", e)
		}
	}
}

func TestFixFolder(t *testing.T) {
	i := supervisortest.Start(t)
	if err := os.Remove(filepath.Join(i.Dir(), "conf.d")); err != nil {
		t.Fatal(err)
	}
	d, _, _ := newDoctor(t, i.ConfigPath(), "", nil)
	v, err := d.Fix("folder", onlyFix(t, d.Run()).Key)
	if err != nil || v.Failure != nil || v.Situation != string(doctor.Ready) {
		t.Fatalf("%v %+v", err, v)
	}
}

// orphanOf starts a program of conf without a supervisord, as a killed one
// leaves it.
func orphanOf(t *testing.T, include string) int {
	t.Helper()
	dir := t.TempDir()
	work := filepath.Join(dir, "work.sh")
	writeFile(t, work, "while :; do sleep 0.1; done\n", 0o700)
	writeFile(t, filepath.Join(include, "work.ini"), "[program:work]\ncommand=/bin/sh "+work+"\nautostart=false\n", 0o600)
	out, err := exec.Command("/bin/sh", "-c", `/bin/sh "$0" >/dev/null 2>&1 & echo $!`, work).Output()
	if err != nil {
		t.Fatal(err)
	}
	var pid int
	if _, err := fmt.Sscan(string(out), &pid); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	time.Sleep(200 * time.Millisecond)
	return pid
}

func TestLeftShownWhenReadyAndStopped(t *testing.T) {
	i := supervisortest.Start(t)
	pid := orphanOf(t, filepath.Join(i.Dir(), "conf.d"))
	d, _, _ := newDoctor(t, i.ConfigPath(), "", nil)
	d.fixes.procs = procs.List
	v := d.Run()
	if v.Situation != string(doctor.Ready) || len(v.Left) != 1 || v.Left[0].PID != pid || v.Left[0].Program != "work" || !v.Left[0].Mine || v.LeftKey == "" {
		t.Fatalf("%s %+v", v.Situation, v.Left)
	}
	if _, err := d.StopLeft("another key"); !errors.Is(err, ErrFixChanged) {
		t.Fatalf("err = %v", err)
	}
	if v, err := d.StopLeft(v.LeftKey); err != nil || len(v.Left) != 0 || syscall.Kill(pid, 0) == nil {
		t.Fatalf("%v %+v", err, v.Left)
	}
}

func TestLeftOfAnotherUserBlocksAStart(t *testing.T) {
	conf, _ := downConf(t)
	writeFile(t, filepath.Join(filepath.Dir(conf), "conf.d", "w.ini"), "[program:w]\ncommand=/bin/sh /x/work.sh\n", 0o600)
	d, _, _ := newDoctor(t, conf, "", nil)
	d.fixes.procs = func(context.Context) ([]procs.Proc, error) {
		return []procs.Proc{{PID: 41, PPID: 1, UID: 0, Command: "/bin/sh /x/work.sh"}}, nil
	}
	v := d.Run()
	if len(v.Fixes) != 0 || v.Guide == nil || v.Guide.ID != fix.GuideLeftOther || v.Guide.Commands != "sudo kill 41" || len(v.Left) != 1 || v.Left[0].Mine || v.Left[0].Owner != "root" || v.LeftCommand != "sudo kill 41" {
		t.Fatalf("%+v %+v", v.Guide, v.Left)
	}
}

func TestAnotherUsersSupervisordIsNamed(t *testing.T) {
	conf, _ := downConf(t)
	d, _, _ := newDoctor(t, conf, "", nil)
	d.fixes.procs = func(context.Context) ([]procs.Proc, error) {
		return []procs.Proc{{PID: 41, PPID: 1, UID: 0, Command: "supervisord -c " + conf}}, nil
	}
	v := d.Run()
	if len(v.Fixes) != 0 || v.Guide == nil || v.Guide.ID != fix.GuideAliveOther || !strings.Contains(v.Guide.Text, "root") || !strings.Contains(v.Guide.Text, "41") {
		t.Fatalf("%+v %+v", v.Fixes, v.Guide)
	}
}

// A supervisord whose socket file is gone looks stopped. A second one would
// run every program twice.
func TestNoSecondSupervisord(t *testing.T) {
	real, err := exec.LookPath("supervisord")
	if err != nil || testing.Short() {
		t.Skip("needs supervisord")
	}
	conf, _ := downConf(t)
	dir := filepath.Dir(conf)
	writeFile(t, filepath.Join(dir, "work.sh"), "while :; do sleep 0.1; done\n", 0o700)
	writeFile(t, filepath.Join(dir, "conf.d", "w.ini"), "[program:w]\ncommand=/bin/sh "+dir+"/work.sh\n", 0o600)
	count := func() (sups, works int) {
		ps, _ := procs.List(context.Background())
		for _, p := range ps {
			if strings.HasSuffix(p.Command, "/bin/sh "+dir+"/work.sh") {
				works++
			}
		}
		return len(procs.Using(ps, conf, procs.Cwd)), works
	}
	t.Cleanup(func() {
		ps, _ := procs.List(context.Background())
		for _, s := range procs.Using(ps, conf, procs.Cwd) {
			_ = syscall.Kill(s.PID, syscall.SIGTERM)
		}
	})
	if out, err := exec.Command(real, "-c", conf).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	sock := filepath.Join(dir, "dead.sock")
	for range 100 {
		if c, err := net.Dial("unix", sock); err == nil {
			_ = c.Close()
			if _, w := count(); w == 1 {
				break
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err := os.Remove(sock); err != nil {
		t.Fatal(err)
	}
	d, _, _ := newDoctor(t, conf, "", nil)
	d.startWait = 10 * time.Second
	d.find = func() (string, string, error) { return real, "4.2.5", nil }
	d.fixes.procs = procs.List
	p := onlyFix(t, d.Run())
	if len(p.Steps) != 2 {
		t.Fatalf("%+v", p.Steps)
	}
	v, err := d.Fix("start", p.Key)
	if err != nil || v.Situation != string(doctor.Ready) {
		t.Fatalf("%v %+v %+v", err, v, v.Failure)
	}
	cl := supervisor.New(supervisor.UnixTransport{Path: sock})
	defer cl.Close()
	time.Sleep(500 * time.Millisecond)
	if s, w := count(); s != 1 || w != 1 {
		t.Errorf("%d supervisords and %d copies of the program, want one of each", s, w)
	}
}

// What an AI tool gets from diagnose has no fix, no key and no process list.
func TestDiagnoseHasNoFixes(t *testing.T) {
	conf, _ := downConf(t)
	d, _, _ := newDoctor(t, conf, "", nil)
	key := onlyFix(t, d.Run()).Key
	b, err := json.Marshal(d.diagnose())
	if err != nil || strings.Contains(string(b), key) || strings.Contains(string(b), `"Fixes":[{`) {
		t.Errorf("%v %s", err, b)
	}
	if !strings.Contains(string(b), "supervisord -c") {
		t.Error("diagnose lost the command to show")
	}
}

func TestOpenGuideKnowsTwoTargets(t *testing.T) {
	d, _, _ := newDoctor(t, deadConf(t), "", nil)
	var opened []string
	d.openURL = func(u string) error { opened = append(opened, u); return nil }
	d.fixes.installDevTools = func() error { opened = append(opened, "tools"); return nil }
	for _, n := range []string{"homebrew", "devtools"} {
		if err := d.OpenGuide(n); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.OpenGuide("https://evil.example"); err == nil {
		t.Error("it opened an address the page chose")
	}
	if strings.Join(opened, " ") != "https://brew.sh tools" {
		t.Errorf("%v", opened)
	}
}

func TestQuitGuardAsksWhileAFixRuns(t *testing.T) {
	busy, quits := false, 0
	answers := make(chan func(bool), 2)
	g := quitGuard(func() bool { return busy }, func(a func(bool)) { answers <- a }, func() { quits++ })
	if !g() {
		t.Fatal("nothing runs: quit")
	}
	busy = true
	for range 2 {
		if g() {
			t.Fatal("quit while a fix runs")
		}
	}
	(<-answers)(false)
	if len(answers) != 0 {
		t.Error("asked twice at once")
	}
	if g() {
		t.Fatal("Keep working still quit")
	}
	(<-answers)(true)
	if quits != 1 || !g() {
		t.Errorf("Quit anyway: %d quits", quits)
	}
}

func TestOpenTerminalNeedsAPlan(t *testing.T) {
	conf, _ := downConf(t)
	d, _, _ := newDoctor(t, conf, "", nil)
	var shown []string
	d.terminal = func(s string) error { shown = append(shown, s); return nil }
	for _, key := range []string{"", "rm -rf /"} {
		if err := d.OpenTerminal(key); !errors.Is(err, ErrFixChanged) {
			t.Errorf("%q: %v", key, err)
		}
	}
	p := onlyFix(t, d.Run())
	if err := d.OpenTerminal(p.Key); err != nil || len(shown) != 1 || !strings.Contains(shown[0], p.Commands) {
		t.Errorf("%v %q", err, shown)
	}
}

// A folder of root's is fine when the system can ask on each save.
func TestProtectedFolderIsReadyWhereVisorCanAsk(t *testing.T) {
	i := supervisortest.Start(t)
	dir := filepath.Join(i.Dir(), "conf.d")
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	d, _, _ := newDoctor(t, i.ConfigPath(), "", nil)
	d.fixes.canAsk = func() bool { return true }
	if v := d.Run(); v.Situation != string(doctor.Ready) || !strings.Contains(v.Steps[3].Detail, "asks for an administrator when you save") {
		t.Errorf("%s %+v", v.Situation, v.Steps[3])
	}
	d.fixes.rootOnly = func(string) error { return os.ErrPermission }
	if v := d.Run(); v.Situation != string(doctor.NotWritable) {
		t.Errorf("%s", v.Situation)
	}
}

// A supervisord whose config can't be judged isn't stopped, not even when
// its socket is gone.
func TestUncheckedSupervisordIsLeftAlone(t *testing.T) {
	conf, _ := downConf(t)
	d, _, _ := newDoctor(t, conf, "", nil)
	d.fixes.procs = func(context.Context) ([]procs.Proc, error) {
		return []procs.Proc{{PID: os.Getpid(), PPID: 1, UID: os.Getuid(), Command: "supervisord -c " + conf}}, nil
	}
	if p := onlyFix(t, d.Run()); len(p.Steps) != 2 {
		t.Fatalf("%+v", p)
	}
	d.fixes.check = func(context.Context, string, string, string, ...string) (string, bool, bool) {
		return "Error: Format string 'x' for 'program:a.command' contains names ('ENV_X') which cannot be expanded.", false, false
	}
	v := d.Run()
	if len(v.Fixes) != 0 || v.Guide == nil || v.Guide.ID != fix.GuideUnchecked || !strings.Contains(v.Guide.Text, "ENV_") || !strings.HasPrefix(v.Guide.Commands, "kill ") {
		t.Errorf("%+v %+v", v.Fixes, v.Guide)
	}
}

// Project A runs, started with the bare name of its config. Visor looks at
// project B, which is stopped: A is never stopped for it.
func TestAnotherProjectsSupervisordIsLeftAlone(t *testing.T) {
	conf, _ := downConf(t)
	d, _, _ := newDoctor(t, conf, "", nil)
	pid := os.Getpid()
	d.fixes.procs = func(context.Context) ([]procs.Proc, error) {
		return []procs.Proc{{PID: pid, PPID: 1, UID: os.Getuid(), Command: "supervisord -c " + filepath.Base(conf)},
			{PID: pid + 1, PPID: 1, UID: os.Getuid(), Command: "supervisord -c " + filepath.Base(conf)}}, nil
	}
	v := d.Run()
	if len(v.Fixes) != 0 || v.Guide == nil || strings.Contains(v.Guide.Commands, "kill") || !strings.Contains(v.Guide.Text, "can’t tell") || len(v.Doubled) != 0 {
		t.Errorf("%+v %+v %v", v.Fixes, v.Guide, v.Doubled)
	}
}

// Programs written in supervisord.conf itself are programs, too.
func TestLeftoverOfTheMainFile(t *testing.T) {
	conf, _ := downConf(t)
	b, err := os.ReadFile(conf)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, conf, string(b)+"\n[program:inmain]\ncommand=/srv/inmain/worker\n", 0o600)
	d, _, _ := newDoctor(t, conf, "", nil)
	d.fixes.procs = func(context.Context) ([]procs.Proc, error) {
		return []procs.Proc{{PID: 4242, PPID: 1, UID: os.Getuid(), Command: "/srv/inmain/worker"}}, nil
	}
	if v := d.Run(); len(v.Left) != 1 || v.Left[0].Program != "inmain" {
		t.Errorf("%+v", v.Left)
	}
}

// Its own pid file says that the one with the bare name is this one.
func TestPidFileSettlesAGuess(t *testing.T) {
	conf, _ := downConf(t)
	d, _, _ := newDoctor(t, conf, "", nil)
	d.fixes.procs = func(context.Context) ([]procs.Proc, error) {
		return []procs.Proc{{PID: os.Getpid(), PPID: 1, UID: os.Getuid(), Command: "supervisord -c " + filepath.Base(conf)}}, nil
	}
	if v := d.Run(); len(v.Fixes) != 0 {
		t.Fatalf("%+v", v.Fixes)
	}
	writeFile(t, filepath.Join(filepath.Dir(conf), "s.pid"), strconv.Itoa(os.Getpid())+"\n", 0o600)
	if p := onlyFix(t, d.Run()); p.Button != "Start it again" {
		t.Errorf("%+v", p)
	}
}
