package procs

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/touhidurabir/visor/internal/config"
)

const macSup = "/usr/local/Cellar/python@3.13/3.13.2/Frameworks/Python.framework/Versions/3.13/Resources/Python.app/Contents/MacOS/Python /usr/local/opt/supervisor/bin/supervisord -c /usr/local/etc/supervisord.conf --nodaemon"

func TestParse(t *testing.T) {
	got := Parse("    1     0     0 /sbin/launchd\n75423     1   501 php  artisan   horizon\nnot a line\n 9 8 x y\n\n")
	if len(got) != 2 {
		t.Fatalf("%+v", got)
	}
	if got[0] != (Proc{PID: 1, UID: 0, Command: "/sbin/launchd"}) || got[1] != (Proc{PID: 75423, PPID: 1, UID: 501, Command: "php  artisan   horizon"}) {
		t.Errorf("%+v", got)
	}
}

func TestSupervisords(t *testing.T) {
	for cmd, want := range map[string]string{
		macSup: "/usr/local/etc/supervisord.conf",
		"/usr/bin/python3 /usr/bin/supervisord -n -c /etc/supervisor/supervisord.conf": "/etc/supervisor/supervisord.conf",
		"/usr/bin/python3 -s /usr/bin/supervisord --configuration=/etc/s.conf":         "/etc/s.conf",
		"supervisord -c/a.conf":                "/a.conf",
		"supervisord -c /a b/s.conf -n":        "/a b/s.conf",
		"/opt/homebrew/bin/supervisord":        "",
		"python supervisord --configuration x": "x",
	} {
		s := Supervisords([]Proc{{PID: 2, Command: cmd}})
		if len(s) != 1 || s[0].Config != want {
			t.Errorf("%s: %+v, want config %q", cmd, s, want)
		}
	}
	for _, cmd := range []string{"vim supervisord.conf", "grep supervisord", "/bin/zsh -c brew services supervisord -c x", "tail -f /var/log/supervisord", "supervisorctl status", "python manage.py supervisord", ""} {
		if s := Supervisords([]Proc{{Command: cmd}}); len(s) != 0 {
			t.Errorf("%q counts as a supervisord", cmd)
		}
	}
}

func TestUsing(t *testing.T) {
	dir := t.TempDir()
	conf := filepath.Join(dir, "etc", "supervisord.conf")
	if err := os.MkdirAll(filepath.Dir(conf), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(conf, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	cwds := map[int]string{1: dir, 4: dir, 5: "/"}
	cwd := func(pid int) string { return cwds[pid] }
	for _, c := range []struct {
		name string
		p    Proc
		want bool
	}{
		{"the same path", Proc{PID: 9, Command: "supervisord -c " + conf}, true},
		{"another path", Proc{PID: 9, Command: "supervisord -c /x/supervisord.conf"}, false},
		{"relative to its folder", Proc{PID: 1, Command: "supervisord -c etc/supervisord.conf"}, true},
		{"relative, its folder is hidden (root's): it could be ours", Proc{PID: 9, Command: "supervisord -c etc/supervisord.conf"}, true},
		{"no -c, found beside its own bin folder", Proc{PID: 5, Command: dir + "/bin/supervisord"}, true},
		{"no -c, found in its working folder", Proc{PID: 4, Command: "/nowhere/bin/supervisord"}, true},
		{"no -c, somewhere else", Proc{PID: 5, Command: "/nowhere/bin/supervisord"}, false},
	} {
		if got := len(Using([]Proc{c.p}, conf, cwd)) == 1; got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

func TestDescendants(t *testing.T) {
	ps := []Proc{{PID: 10, PPID: 1}, {PID: 11, PPID: 10}, {PID: 12, PPID: 11}, {PID: 20, PPID: 1}}
	if got := Descendants(ps, 10); len(got) != 2 || got[0].PID != 11 || got[1].PID != 12 {
		t.Errorf("%+v", got)
	}
}

func TestLeftRunning(t *testing.T) {
	me := os.Getuid()
	programs := []Program{
		{Name: "horizon", Command: "php /x/artisan horizon", Signal: syscall.SIGTERM},
		{Name: "rel", Command: "php artisan horizon", Dir: "/proj", Signal: syscall.SIGINT},
		{Name: "bare", Command: "redis-server"},
	}
	ps := []Proc{
		{PID: 1, Command: "/sbin/launchd"},
		{PID: 5, PPID: 1, UID: me, Command: macSup},
		{PID: 6, PPID: 5, UID: me, Command: "php /x/artisan horizon"},      // supervisord's own
		{PID: 7, PPID: 1, UID: me, Command: "php /x/artisan horizon"},      // left
		{PID: 8, PPID: 7, UID: me, Command: "php /x/artisan horizon:work"}, // its child
		{PID: 9, PPID: 1, UID: me + 1, Command: "php /x/artisan horizon"},  // left, not mine
		{PID: 10, PPID: 1, UID: me, Command: "php /y/artisan horizon"},     // another app
		{PID: 11, PPID: 1, UID: me, Command: "php artisan horizon"},        // left, in /proj
		{PID: 12, PPID: 1, UID: me, Command: "php artisan horizon"},        // another folder
		{PID: 13, PPID: 1, UID: me, Command: "redis-server"},               // no folder to tell by
		{PID: 14, PPID: 99, UID: me, Command: "php /x/artisan horizon"},    // run by hand in a terminal
		{PID: 99, PPID: 1, UID: me, Command: "-zsh"},
		{PID: 50, PPID: 1, UID: me, Command: "/usr/lib/systemd/systemd --user"},
		{PID: 51, PPID: 50, UID: me, Command: "php /x/artisan horizon"}, // systemd adopted it
	}
	cwd := func(pid int) string { return map[int]string{11: "/proj", 12: "/other", 13: "/"}[pid] }
	got := map[int]Left{}
	for _, l := range LeftRunning(ps, programs, cwd) {
		got[l.PID] = l
	}
	if len(got) != 4 || !got[7].Mine || got[9].Mine || got[7].Program != "horizon" || got[11].Program != "rel" || got[11].Signal != syscall.SIGINT || got[51].PID == 0 {
		t.Errorf("%+v", got)
	}
}

func TestProgramsExpandEachCopy(t *testing.T) {
	dir := t.TempDir()
	body := "[program:work]\ncommand=/bin/w '%(here)s/a b' --n=%(process_num)02d --p=%(program_name)s-%(group_name)s\nnumprocs=2\nprocess_name=%(program_name)s_%(process_num)d\nstopsignal=QUIT\nstopasgroup=true\ndirectory=/srv\n\n[program:bad]\ncommand=/bin/x 'unclosed\n\n[program:empty]\nautostart=true\n"
	if err := os.WriteFile(filepath.Join(dir, "a.ini"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	inv, err := config.LoadInventory(config.Discovery{IncludeGlobs: []string{dir + "/*.ini"}})
	if err != nil {
		t.Fatal(err)
	}
	ps := Programs(inv)
	if len(ps) != 2 {
		t.Fatalf("%+v", ps)
	}
	if ps[1].Command != "/bin/w "+dir+"/a b --n=01 --p=work-work" || ps[1].Signal != syscall.SIGQUIT || !ps[1].Group || ps[1].Dir != "/srv" || ps[1].Name != "work" {
		t.Errorf("%+v", ps[1])
	}
}

// orphan starts a process whose parent has ended, as a killed supervisord
// leaves its programs.
func orphan(t *testing.T, dir, script string) Proc {
	t.Helper()
	path := filepath.Join(dir, "work.sh")
	if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("/bin/sh", "-c", `/bin/sh "$0" >/dev/null 2>&1 & echo $!`, path).Output()
	if err != nil {
		t.Fatal(err)
	}
	var pid int
	for _, c := range string(out) {
		if c >= '0' && c <= '9' {
			pid = pid*10 + int(c-'0')
		}
	}
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	for range 100 {
		ps, err := List(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range ps {
			if p.PID == pid && p.Command == "/bin/sh "+path {
				return p
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("the orphan never showed in the process list")
	return Proc{}
}

func alive(pid int) bool { return syscall.Kill(pid, 0) == nil }

func TestStopSignalsOnlyTheSameProcess(t *testing.T) {
	p := orphan(t, t.TempDir(), "while :; do sleep 0.1; done\n")
	other := p
	other.Command = "php /x/artisan horizon" // the number belongs to another program by now
	still, err := Stop(context.Background(), []Left{{Proc: other, Signal: syscall.SIGTERM}}, time.Second)
	if err != nil || len(still) != 0 || !alive(p.PID) {
		t.Fatalf("still %+v, err %v, alive %v: want it left alone", still, err, alive(p.PID))
	}
	still, err = Stop(context.Background(), []Left{{Proc: p, Signal: syscall.SIGTERM}}, 5*time.Second)
	if err != nil || len(still) != 0 {
		t.Fatalf("still %+v, err %v", still, err)
	}
}

func TestStopNeverKills(t *testing.T) {
	p := orphan(t, t.TempDir(), "trap '' TERM\nwhile :; do sleep 0.1; done\n")
	time.Sleep(200 * time.Millisecond) // the trap is set
	still, err := Stop(context.Background(), []Left{{Proc: p, Signal: syscall.SIGTERM}}, 500*time.Millisecond)
	if err != nil || len(still) != 1 || !alive(p.PID) {
		t.Fatalf("still %+v, err %v, alive %v: want it named and alive", still, err, alive(p.PID))
	}
}

func TestCwdAndStartTime(t *testing.T) {
	want, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if got := Cwd(os.Getpid()); got != want {
		t.Errorf("Cwd = %q, want %q", got, want)
	}
	a, err := StartTime(context.Background(), os.Getpid())
	if err != nil || a == "" {
		t.Errorf("StartTime = %q, %v", a, err)
	}
	if s, err := StartTime(context.Background(), 1<<30); err == nil {
		t.Errorf("a process that isn't there started at %q", s)
	}
}
