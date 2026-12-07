package admin

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/touhidurabir/visor/internal/platform"
)

func onLinux(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("Linux's")
	}
}

func hash(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

// framed runs an operation the way pkexec's shell gets it, as the tester,
// with stand-ins first in its PATH and otherwise only the allowed programs.
func framed(t *testing.T, o Op, standIns ...string) Result {
	t.Helper()
	if os.Getuid() == 0 {
		t.Skip("never as root")
	}
	in := bytes.Replace(frame(o), []byte("PATH=/usr/sbin:/usr/bin:/sbin:/bin"), []byte("PATH="+strings.Join(append(standIns, programs(t)), ":")), 1)
	cmd := exec.Command("/bin/sh")
	cmd.Stdin = bytes.NewReader(in)
	out, _ := cmd.CombinedOutput()
	r, ok := result(string(out))
	if !ok {
		t.Fatalf("no exit line: %s", out)
	}
	return r
}

func TestFrame(t *testing.T) {
	if runtime.GOOS == "darwin" {
		allowedHere := allowed["darwin"]
		allowed["darwin"] = append(allowedHere, "base64", "cat")
		t.Cleanup(func() { allowed["darwin"] = allowedHere })
	}
	big := bytes.Repeat([]byte("0123456789abcde\n"), MaxFile/16)
	files := [][]byte{{}, big, []byte("VISOR_2\nVISOR-EXIT:0\n$(touch x)'\"\x00ü"), []byte("no end")}
	dir := t.TempDir()
	o := Op{body: `for a in "$@"; do printf '[%s]\n' "$a"; done
cat
file0 > ` + dir + `/0; file1 > ` + dir + `/1; file2 > ` + dir + `/2; file3 > ` + dir + `/3
return 7`, args: nasty, files: files}
	r := framed(t, o)
	if want := "[" + strings.Join(nasty, "]\n[") + "]"; r.Code != 7 || r.Output != want {
		t.Errorf("code %d\ngot  %q\nwant %q", r.Code, r.Output, want)
	}
	for i, f := range files {
		if got, err := os.ReadFile(filepath.Join(dir, itoa(i))); err != nil || !bytes.Equal(got, f) {
			t.Errorf("file %d: %v, %d bytes, want %d", i, err, len(got), len(f))
		}
	}
}

func TestLinuxValuesAreChecked(t *testing.T) {
	for name, err := range map[string]error{
		"a unit that is a command": second(StartUnit("supervisor; rm", "/etc/supervisor/supervisord.conf")),
		"an option as unit":        second(StartUnit("--now", "/etc/supervisor/supervisord.conf")),
		"no unit":                  second(StartUnit("", "/etc/supervisor/supervisord.conf")),
		"a strange config":         second(StartUnit("supervisor", "/etc/$(x)")),
		"a user with an option":    second(Setup(platform.FamilyDebian, "-G")),
		"no user":                  second(Setup(platform.FamilyDebian, "")),
		"a user with a line break": second(Setup(platform.FamilyDebian, "penny\nx")),
		"another distro":           second(Setup(platform.FamilyFedora, "penny")),
		"an empty config":          second(ChangeConf("/etc/s.conf", nil, hash(nil), "supervisor", 0)),
		"no hash":                  second(ChangeConf("/etc/s.conf", []byte("x"), "", "supervisor", 0)),
		"no change":                second(ChangeFiles(nil)),
		"a relative path":          second(ChangeFiles([]Change{{Path: "x", Content: []byte("x")}})),
		"dot dot":                  second(ChangeFiles([]Change{{Path: "/etc/x/../shadow", Content: []byte("x")}})),
		"twice the same":           second(ChangeFiles([]Change{{Path: "/etc/s/a", Content: []byte("x")}, {Path: "/etc/s/a", Content: []byte("x")}})),
		"too big":                  second(ChangeFiles([]Change{{Path: "/etc/s/a", Content: make([]byte, MaxFile+1)}})),
		"open to all":              second(ChangeFiles([]Change{{Path: "/etc/s/a", Content: []byte("x"), Mode: 0o666}})),
		"nothing to do":            second(ChangeFiles([]Change{{Path: "/etc/s/a"}})),
	} {
		if !errors.Is(err, ErrValue) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func second(_ Op, err error) error { return err }

func TestChangeFiles(t *testing.T) {
	onLinux(t)
	dir := filepath.Join(mkClosed(t), "conf d")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := func(n string) string { return filepath.Join(dir, n) }
	read := func(n string) string {
		b, err := os.ReadFile(p(n))
		if err != nil {
			return "-"
		}
		return string(b)
	}
	names := func() string {
		es, _ := os.ReadDir(dir)
		var n []string
		for _, e := range es {
			n = append(n, e.Name())
		}
		return strings.Join(n, " ")
	}
	write(t, p("secret.conf"), "old", 0o600)
	write(t, p("gone.conf"), "bye", 0o644)
	run := func(c ...Change) Result {
		t.Helper()
		o, err := changeFilesAs(c, os.Getuid())
		if err != nil {
			t.Fatal(err)
		}
		return framed(t, o)
	}

	r := run(Change{Path: p("secret.conf"), Content: []byte("new"), Hash: hash([]byte("old"))}, Change{Path: p("a b.conf"), Content: []byte("A")},
		Change{Path: p("gone.conf"), Hash: hash([]byte("bye"))}, Change{Path: p("restored.conf"), Content: []byte("S"), Mode: 0o600})
	if r.Code != 0 || read("secret.conf") != "new" || read("a b.conf") != "A" || names() != "a b.conf restored.conf secret.conf" {
		t.Fatalf("%+v %s", r, names())
	}
	for n, mode := range map[string]os.FileMode{"secret.conf": 0o600, "a b.conf": 0o644, "restored.conf": 0o600} {
		if fi, err := os.Stat(p(n)); err != nil || fi.Mode().Perm() != mode {
			t.Errorf("%s: %v %v, want %o", n, err, fi.Mode(), mode)
		}
	}

	// All or none: the second change is refused, so the first isn't made.
	first := Change{Path: p("first.conf"), Content: []byte("1")}
	for name, c := range map[string]struct {
		second Change
		want   int
	}{
		"changed meanwhile": {Change{Path: p("secret.conf"), Content: []byte("x"), Hash: hash([]byte("old"))}, CodeChanged},
		"there already":     {Change{Path: p("a b.conf"), Content: []byte("x")}, CodeExists},
		"deleted meanwhile": {Change{Path: p("gone.conf"), Hash: hash([]byte("bye"))}, CodeUnsafe},
		"no such folder":    {Change{Path: dir + "/nope/x.conf", Content: []byte("x")}, CodeUnsafe},
	} {
		if r := run(first, c.second); r.Code != c.want || names() != "a b.conf restored.conf secret.conf" {
			t.Errorf("%s: %+v %s", name, r, names())
		}
	}
	if err := os.Symlink(p("secret.conf"), p("link.conf")); err != nil {
		t.Fatal(err)
	}
	if r := run(Change{Path: p("link.conf"), Content: []byte("x"), Hash: hash([]byte("new"))}); r.Code != CodeUnsafe || read("secret.conf") != "new" {
		t.Errorf("a link: %+v", r)
	}
	if err := os.Chmod(dir, 0o775); err != nil {
		t.Fatal(err)
	}
	if r := run(first); r.Code != CodeUnsafe {
		t.Errorf("a folder others can write: %+v", r)
	}
}

// service runs a real supervisord in a closed folder, with stand-ins that
// start it as systemd would.
func service(t *testing.T, program string) (conf, bin string) {
	t.Helper()
	onLinux(t)
	sup, err := exec.LookPath("supervisord")
	if err != nil || testing.Short() {
		t.Skip("needs supervisord")
	}
	dir := mkClosed(t)
	conf, bin = dir+"/supervisord.conf", t.TempDir()
	write(t, conf, "[unix_http_server]\nfile="+dir+"/s.sock\nchmod=0700\n\n[supervisord]\nlogfile="+dir+"/s.log\npidfile="+dir+"/s.pid\nchildlogdir="+dir+"\n\n[rpcinterface:supervisor]\nsupervisor.rpcinterface_factory = supervisor.rpcinterface:make_main_rpcinterface\n\n[supervisorctl]\nserverurl=unix://"+dir+"/s.sock\n\n[include]\nfiles="+dir+"/*.ini\n", 0o644)
	if program != "" {
		write(t, dir+"/p.ini", program, 0o644)
	}
	stop := "[ ! -f " + dir + "/s.pid ] || kill $(cat " + dir + "/s.pid) 2>/dev/null\n"
	write(t, bin+"/systemctl", "#!/bin/sh\nPATH=/usr/bin:/bin\necho \"$*\" >> "+bin+"/calls\ncase $1 in\nrestart) "+stop+"sleep 1; "+sup+" -c "+conf+";;\nenable) case $2 in --now) "+sup+" -c "+conf+";; esac;;\nesac\nexit 0\n", 0o755)
	t.Cleanup(func() {
		_ = exec.Command("/bin/sh", "-c", stop).Run()
		time.Sleep(time.Second)
	})
	return conf, bin
}

func start(t *testing.T, conf string) {
	t.Helper()
	if out, err := exec.Command("supervisord", "-c", conf).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	for range 100 {
		if exec.Command("supervisorctl", "-c", conf, "pid").Run() == nil {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("it never answered")
}

func TestChangeConf(t *testing.T) {
	slowDir := t.TempDir()
	write(t, slowDir+"/slow.sh", "#!/bin/sh\ntrap 'sleep 35; exit 0' TERM\nwhile :; do sleep 0.2; done\n", 0o755)
	conf, bin := service(t, "[program:slow]\ncommand="+slowDir+"/slow.sh\nstopwaitsecs=60\n")
	start(t, conf)
	time.Sleep(1500 * time.Millisecond)
	old, _ := os.ReadFile(conf)
	me := itoa(os.Getuid())
	next := bytes.Replace(old, []byte("[unix_http_server]\n"), []byte("[unix_http_server]\nchown="+me+"\n"), 1)
	run := func(next []byte, h string) Result {
		o, err := changeConfAs(conf, next, h, "supervisor", time.Minute, os.Getuid())
		if err != nil {
			t.Fatal(err)
		}
		return framed(t, o, bin)
	}
	// A program that takes 35 seconds to stop doesn't trigger the undo.
	if r := run(next, hash(old)); r.Code != 0 {
		t.Fatalf("%+v", r)
	}
	if now, _ := os.ReadFile(conf); !bytes.Equal(now, next) {
		t.Error("the change isn't there")
	}
	if r := run(old, hash(old)); r.Code != CodeChanged {
		t.Errorf("changed meanwhile: %+v", r)
	}
	if _, err := os.Stat(bin + "/calls"); err == nil {
		t.Error("systemctl was used although supervisord never ended")
	}
}

func TestChangeConfUndone(t *testing.T) {
	conf, bin := service(t, "[program:ok]\ncommand=sleep 600\n")
	start(t, conf)
	old, _ := os.ReadFile(conf)
	o, err := changeConfAs(conf, append(bytes.Clone(old), []byte("\n[program:bad]\n")...), hash(old), "supervisor", 0, os.Getuid())
	if err != nil {
		t.Fatal(err)
	}
	if r := framed(t, o, bin); r.Code != CodeUndone {
		t.Fatalf("%+v", r)
	}
	if now, _ := os.ReadFile(conf); !bytes.Equal(now, old) {
		t.Error("the old config isn't back")
	}
}

// apt is a stand-in for apt-get and apt-cache.
func apt(t *testing.T, bin, get, cache string) {
	t.Helper()
	write(t, bin+"/apt-get", "#!/bin/sh\nPATH=/usr/bin:/bin\necho \"apt-get $*\" >> "+bin+"/calls\n"+get+"\n", 0o755)
	write(t, bin+"/apt-cache", "#!/bin/sh\nPATH=/usr/bin:/bin\n"+cache+"\n", 0o755)
}

func TestSetupScript(t *testing.T) {
	me := itoa(os.Getuid())
	run := func(conf, bin string) Result {
		o, err := setupIn(platform.FamilyDebian, me, os.Getuid(), conf)
		if err != nil {
			t.Fatal(err)
		}
		return framed(t, o, bin)
	}

	conf, bin := service(t, "")
	packaged, _ := os.ReadFile(conf)
	apt(t, bin, "exit 0", "exit 100") // not in the lists yet: update first
	r := run(conf, bin)
	now, _ := os.ReadFile(conf)
	if r.Code != 0 || !strings.Contains(string(now), "[unix_http_server]\nchown="+me+"\n") || strings.Replace(string(now), "chown="+me+"\n", "", 1) != string(packaged) {
		t.Fatalf("%+v\n%s", r, now)
	}
	if b, _ := os.ReadFile(bin + "/calls"); string(b) != "apt-get update\napt-get install -y -o DPkg::Lock::Timeout=60 supervisor\nenable supervisor\nrestart supervisor\n" {
		t.Errorf("calls: %s", b)
	}
	if !strings.Contains(r.Output, "VISOR-OLD:") {
		t.Error("the old config doesn't come back for the backup")
	}

	// A locked apt changes nothing.
	conf, bin = service(t, "")
	packaged, _ = os.ReadFile(conf)
	apt(t, bin, "echo 'E: Could not get lock'; exit 100", "exit 0")
	r = run(conf, bin)
	if now, _ := os.ReadFile(conf); r.Code != CodeInstall || !bytes.Equal(now, packaged) || !strings.Contains(r.Output, "Could not get lock") {
		t.Errorf("locked: %+v", r)
	}

	// Installed, but it can't start at all: the old config is back.
	conf, bin = service(t, "[program:bad]\n")
	packaged, _ = os.ReadFile(conf)
	apt(t, bin, "exit 0", "exit 0")
	r = run(conf, bin)
	if now, _ := os.ReadFile(conf); r.Code != CodeGone || !bytes.Equal(now, packaged) {
		t.Errorf("can't start: %+v", r)
	}

	// Somebody's own chown= stays.
	conf, bin = service(t, "")
	own := bytes.Replace(packaged, []byte("chmod=0700"), []byte("chown="+me+":"+itoa(os.Getgid())), 1)
	write(t, conf, strings.ReplaceAll(string(own), filepath.Dir(confOf(own)), filepath.Dir(conf)), 0o644)
	before, _ := os.ReadFile(conf)
	apt(t, bin, "exit 0", "exit 0")
	r = run(conf, bin)
	if now, _ := os.ReadFile(conf); r.Code != 0 || !bytes.Equal(now, before) {
		t.Errorf("own chown: %+v\n%s", r, now)
	}
}

// confOf is the socket's path in a test's config.
func confOf(b []byte) string {
	_, s, _ := strings.Cut(string(b), "file=")
	s, _, _ = strings.Cut(s, "\n")
	return s
}

func TestStartUnitNeverASecond(t *testing.T) {
	conf, bin := service(t, "")
	o, err := startUnitAs("supervisor", conf, os.Getuid())
	if err != nil {
		t.Fatal(err)
	}
	if r := framed(t, o, bin); r.Code != 0 {
		t.Fatalf("%+v", r)
	}
	if r := framed(t, o, bin); r.Code != CodeOther {
		t.Errorf("started a second one: %+v", r)
	}
}

// A supervisorctl that can't reach supervisord: the old file comes back, and
// the supervisord that runs is left alone.
func TestChangeConfRefusedReload(t *testing.T) {
	conf, bin := service(t, "[program:ok]\ncommand=sleep 600\n")
	b, _ := os.ReadFile(conf)
	write(t, conf, strings.Replace(string(b), "serverurl=unix://", "serverurl=unix:///nope", 1), 0o644)
	if out, err := exec.Command("supervisord", "-c", conf).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	time.Sleep(2 * time.Second)
	old, _ := os.ReadFile(conf)
	o, err := changeConfAs(conf, append(bytes.Clone(old), '\n'), hash(old), "supervisor", 0, os.Getuid())
	if err != nil {
		t.Fatal(err)
	}
	if r := framed(t, o, bin); r.Code != CodeRefused {
		t.Errorf("%+v", r)
	}
	if now, _ := os.ReadFile(conf); !bytes.Equal(now, old) {
		t.Error("the old config isn't back")
	}
	if _, err := os.Stat(bin + "/calls"); err == nil {
		t.Error("systemctl restarted one that runs")
	}
}

func TestStartUnitOnlyWithRootsConfig(t *testing.T) {
	conf, bin := service(t, "")
	if err := os.Chmod(conf, 0o666); err != nil {
		t.Fatal(err)
	}
	o, _ := startUnitAs("supervisor", conf, os.Getuid())
	if r := framed(t, o, bin); r.Code != CodeUnsafe {
		t.Errorf("%+v", r)
	}
	if _, err := os.Stat(bin + "/calls"); err == nil {
		t.Error("systemctl was called")
	}
}

// An old conf.d is still there, so the package has started its programs by
// the time the config changes: supervisord reloads, and systemctl restart
// doesn't end it.
func TestSetupReloadsOneThatRuns(t *testing.T) {
	conf, bin := service(t, "[program:ok]\ncommand=sleep 600\n")
	if out, err := exec.Command("supervisord", "-c", conf).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	time.Sleep(2 * time.Second)
	apt(t, bin, "exit 0", "exit 0")
	o, err := setupIn(platform.FamilyDebian, itoa(os.Getuid()), os.Getuid(), conf)
	if err != nil {
		t.Fatal(err)
	}
	if r := framed(t, o, bin); r.Code != 0 {
		t.Errorf("%+v", r)
	}
	if b, _ := os.ReadFile(bin + "/calls"); strings.Contains(string(b), "restart") {
		t.Errorf("calls: %s", b)
	}
}
