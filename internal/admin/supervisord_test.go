package admin

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/touhidurabir/visor/internal/procs"
	"github.com/touhidurabir/visor/internal/supervisor"
	"github.com/touhidurabir/visor/internal/supervisor/supervisortest"
)

const brewJob = "homebrew.mxcl.supervisor"

func write(t *testing.T, path, body string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
}

func onMac(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "darwin" {
		t.Skip("a Mac's")
	}
}

// slow runs a program that needs some seconds to stop.
func slow(t *testing.T, seconds string) (*supervisortest.Instance, string) {
	t.Helper()
	dir := t.TempDir()
	write(t, dir+"/slow.sh", "#!/bin/sh\ntrap 'sleep "+seconds+"; exit 0' TERM\nwhile :; do sleep 0.2; done\n", 0o700)
	i := supervisortest.Start(t, supervisortest.Program{Name: "slow", Command: dir + "/slow.sh", Extra: map[string]string{"stopwaitsecs": "60"}})
	i.WaitFor(t, "slow", supervisor.StateRunning)
	return i, dir
}

func target(t *testing.T, i *supervisortest.Instance, label string) Target {
	t.Helper()
	ps, err := procs.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	alive := procs.Using(ps, i.ConfigPath(), procs.Cwd)
	if len(alive) != 1 {
		t.Fatalf("%+v", alive)
	}
	started, err := procs.StartTime(context.Background(), alive[0].PID)
	if err != nil {
		t.Fatal(err)
	}
	return Target{PID: alive[0].PID, Started: started, Socket: i.Socket(), Label: label, StopWait: 60 * time.Second}
}

// launchd is a stand-in for launchctl that does what launchd does to
// Homebrew's job: SIGTERM, five seconds, SIGKILL. calls lists its arguments.
func launchd(t *testing.T, pid int) (bin, jobs, calls string) {
	t.Helper()
	bin, jobs = t.TempDir(), mkClosed(t)
	calls = bin + "/calls"
	write(t, bin+"/launchctl", "#!/bin/sh\necho \"$*\" >> "+calls+"\nkill "+itoa(pid)+"\nn=0\nwhile kill -0 "+itoa(pid)+" 2>/dev/null && [ $n -lt 50 ]; do n=$((n+1)); /bin/sleep 0.1; done\nkill -9 "+itoa(pid)+" 2>/dev/null\nexit 0\n", 0o700)
	write(t, jobs+"/"+brewJob+".plist", "<plist/>", 0o644)
	return bin, jobs, calls
}

// mkClosed is a folder nobody else can write to, all the way up. Linux's
// /tmp isn't: there it is in the tester's home.
func mkClosed(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if rootOnly(dir, os.Getuid(), os.Lstat) == nil {
		return dir
	}
	home, _ := os.UserHomeDir()
	if dir, err = os.MkdirTemp(home, ".visor-test-"); err != nil {
		t.Skip(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if err := rootOnly(dir, os.Getuid(), os.Lstat); err != nil {
		t.Skipf("no closed folder here: %v", err)
	}
	return dir
}

func left(t *testing.T, dir string) (out []string) {
	t.Helper()
	ps, err := procs.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range ps {
		if strings.Contains(p.Command, dir) {
			out = append(out, p.Command)
		}
	}
	return out
}

func TestTakeOverScript(t *testing.T) {
	onMac(t)
	i, dir := slow(t, "8") // longer than launchd waits
	tg := target(t, i, brewJob)
	bin, jobs, calls := launchd(t, tg.PID)
	o, err := takeOverIn(tg, os.Getuid(), jobs)
	if err != nil {
		t.Fatal(err)
	}
	if r := sh(t, o, bin); r.Code != 0 {
		t.Fatalf("%+v", r)
	}
	if l := left(t, dir); len(l) != 0 {
		t.Errorf("left running: %v", l)
	}
	if b, _ := os.ReadFile(calls); string(b) != "bootout system/"+brewJob+"\n" {
		t.Errorf("launchctl %q", b)
	}
	if _, err := os.Stat(jobs + "/" + brewJob + ".plist"); err == nil {
		t.Error("the job's file is still there: it comes back when the Mac restarts")
	}
}

func TestTakeOverOfOneStartedByHand(t *testing.T) {
	onMac(t)
	i, dir := slow(t, "1")
	o, err := takeOverIn(target(t, i, ""), os.Getuid(), "/nonexistent")
	if err != nil {
		t.Fatal(err)
	}
	if r := sh(t, o); r.Code != 0 {
		t.Fatalf("%+v", r)
	}
	if l := left(t, dir); len(l) != 0 {
		t.Errorf("left running: %v", l)
	}
}

// impostor listens where supervisord does and says yes to everything.
func impostor(t *testing.T, path string) {
	t.Helper()
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("<methodResponse><params/></methodResponse>"))
	}), ReadHeaderTimeout: time.Second}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { _ = srv.Close() })
}

// A socket that says the programs stopped while one still runs: the job
// stays, so nothing is left alone.
func TestTakeOverStopsBeforeBootout(t *testing.T) {
	onMac(t)
	i, _ := slow(t, "1")
	tg := target(t, i, brewJob)
	bin, jobs, calls := launchd(t, tg.PID)
	tg.Socket = filepath.Join(i.Dir(), "fake.sock")
	impostor(t, tg.Socket)
	o, err := takeOverIn(tg, os.Getuid(), jobs)
	if err != nil {
		t.Fatal(err)
	}
	if r := sh(t, o, bin); r.Code != CodeLeft || !strings.Contains(r.Output, "Still running below it") || strings.Contains(r.Output, "slow.sh") {
		t.Fatalf("%+v", r)
	}
	if _, err := os.Stat(calls); err == nil {
		t.Error("launchctl was called")
	}
	if _, err := os.Stat(jobs + "/" + brewJob + ".plist"); err != nil {
		t.Error(err)
	}
}

func TestTakeOverChecksTheProcess(t *testing.T) {
	onMac(t)
	i, _ := slow(t, "1")
	good := target(t, i, brewJob)
	bin, jobs, calls := launchd(t, good.PID)
	other, sock, owner := good, good, good
	other.Started = "Thu Jan 1 00:00:00 1970"
	sock.Socket = i.ConfigPath() // not a socket
	for _, c := range []struct {
		name  string
		t     Target
		owner int
		want  int
	}{
		{"another process has its number", other, os.Getuid(), CodeOther},
		{"not a socket", sock, os.Getuid(), CodeSocket},
		{"not the owner's", owner, os.Getuid() + 1, CodeOther},
	} {
		o, err := takeOverIn(c.t, c.owner, jobs)
		if err != nil {
			t.Fatal(err)
		}
		if r := sh(t, o, bin); r.Code != c.want {
			t.Errorf("%s: %+v, want %d", c.name, r, c.want)
		}
	}
	// A jobs folder others can write: root removes nothing there.
	if err := os.Chmod(jobs, 0o777); err != nil {
		t.Fatal(err)
	}
	o, _ := takeOverIn(good, os.Getuid(), jobs)
	if r := sh(t, o, bin); r.Code != CodeUnsafe {
		t.Errorf("open folder: %+v", r)
	}
	i.WaitFor(t, "slow", supervisor.StateRunning)
	if _, err := os.Stat(calls); err == nil {
		t.Error("launchctl was called")
	}
}

func TestTargetsAreChecked(t *testing.T) {
	good := Target{PID: 77, Started: "Mon Dec 7 18:20:01 2026", Socket: "/x/s.sock", Label: brewJob}
	for name, change := range map[string]func(*Target){
		"launchd itself":   func(t *Target) { t.PID = 1 },
		"no process":       func(t *Target) { t.PID = 0 },
		"a strange time":   func(t *Target) { t.Started = "now; rm" },
		"relative socket":  func(t *Target) { t.Socket = "s.sock" },
		"a line break":     func(t *Target) { t.Socket = "/x\ny" },
		"endless programs": func(t *Target) { t.StopWait = 48 * time.Hour },
		"somebody's job":   func(t *Target) { t.Label = "com.example.supervisor" },
		"a path as label":  func(t *Target) { t.Label = "../x" },
	} {
		bad := good
		change(&bad)
		if _, err := TakeOver(bad); !errors.Is(err, ErrValue) {
			t.Errorf("%s: %v", name, err)
		}
	}
	o, err := TakeOver(good)
	if err != nil || !strings.Contains(o.Shown(), "stop all") || !strings.Contains(o.Shown(), "sudo launchctl bootout system/"+brewJob) || o.args[3] != "0" || o.args[6] != launchDaemons {
		t.Errorf("%v %+v", err, o)
	}
}

func TestShownCommandsAreQuoted(t *testing.T) {
	o, err := Restart(Target{PID: 77, Started: "Mon Dec 7 18:20:01 2026", Socket: "/x/it's; touch y"})
	if want := `sudo supervisorctl -s 'unix:///x/it'\''s; touch y' reload`; err != nil || o.Shown() != want {
		t.Errorf("%v %s", err, o.Shown())
	}
}

func TestRestartScript(t *testing.T) {
	onMac(t)
	i, dir := slow(t, "3")
	tg := target(t, i, "")
	o, err := restartAs(tg, os.Getuid())
	if err != nil {
		t.Fatal(err)
	}
	if r := sh(t, o); r.Code != 0 {
		t.Fatalf("%+v", r)
	}
	i.WaitFor(t, "slow", supervisor.StateRunning)
	if now := target(t, i, ""); now.PID != tg.PID {
		t.Errorf("another process: %d, was %d", now.PID, tg.PID)
	}
	if l := left(t, dir); len(l) != 1 {
		t.Errorf("want its program once: %v", l)
	}
}

// supervisord ends for good when a config can't be read: the script says so.
func TestRestartThatNeverComesBack(t *testing.T) {
	onMac(t)
	if testing.Short() {
		t.Skip("takes 30 seconds")
	}
	i := supervisortest.Start(t)
	tg := target(t, i, "")
	write(t, filepath.Join(i.Dir(), "conf.d", "bad.ini"), "[program:bad]\n", 0o600)
	o, _ := restartAs(tg, os.Getuid())
	if r := sh(t, o); r.Code != CodeGone {
		t.Errorf("%+v", r)
	}
}
