package app

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/touhidurabir/visor/internal/admin"
	"github.com/touhidurabir/visor/internal/doctor"
	"github.com/touhidurabir/visor/internal/fix"
	"github.com/touhidurabir/visor/internal/procs"
	"github.com/touhidurabir/visor/internal/supervisor"
	"github.com/touhidurabir/visor/internal/supervisor/supervisortest"
)

type adminFunc func(admin.Op) (admin.Result, error)

func (f adminFunc) Run(_ context.Context, o admin.Op, _ func(string)) (admin.Result, error) {
	return f(o)
}

// closed is a supervisord whose socket is shut for the tester, as root's is.
func closed(t *testing.T, label string) (*DoctorService, *supervisortest.Instance) {
	t.Helper()
	i := supervisortest.Start(t, supervisortest.Sleeper)
	if err := os.Chmod(i.Socket(), 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(i.Socket(), 0o700) })
	d, _, _ := newDoctor(t, i.ConfigPath(), "", nil)
	bin, err := exec.LookPath("supervisord")
	if err != nil {
		t.Skip("needs supervisord")
	}
	d.startWait = 10 * time.Second
	d.find = func() (string, string, error) { return bin, "4.2.5", nil }
	d.fixes.procs, d.fixes.root = procs.List, os.Getuid()
	d.fixes.systemJob = func(context.Context, int) (string, bool) { return label, true }
	return d, i
}

func TestDeniedSaysWhyWhenNothingIsSafe(t *testing.T) {
	d, _ := closed(t, "com.example.supervisor")
	v := d.Run() // the test's config keeps it in the foreground, too
	if v.Situation != string(doctor.Denied) || len(v.Fixes) != 1 || v.Fixes[0].ID != fix.OpenSocket {
		t.Fatalf("%s %+v %+v", v.Situation, v.Fixes, v.Guide)
	}
	d.fixes.systemJob = func(context.Context, int) (string, bool) { return "", true }
	v = d.Run()
	if len(v.Fixes) != 0 || v.Guide == nil || v.Guide.ID != fix.GuideRoot || !strings.Contains(v.Guide.Text, "foreground") {
		t.Fatalf("%+v %+v", v.Fixes, v.Guide)
	}
}

func TestOpenSocketAndPutItBack(t *testing.T) {
	d, i := closed(t, "homebrew.mxcl.supervisor")
	before, _ := os.ReadFile(i.ConfigPath())
	restart := func() {
		_ = os.Chmod(i.Socket(), 0o700)
		_ = i.Client().Restart(context.Background())
		time.Sleep(500 * time.Millisecond)
		i.WaitFor(t, "sleeper", supervisor.StateRunning)
	}
	d.fixes.admin = adminFunc(func(o admin.Op) (admin.Result, error) { restart(); return admin.Result{}, nil })
	v, err := d.Fix("open-socket", onlyFix(t, d.Run()).Key)
	if err != nil || v.Situation != string(doctor.Ready) || !strings.Contains(v.Note, "only you get access") {
		t.Fatalf("%v %+v", err, v)
	}
	back := onlyFix(t, v)
	if back.ID != fix.UndoConf || back.After != string(before) {
		t.Fatalf("%+v", back)
	}
	// Changed by somebody since: there is nothing left to put back.
	after, _ := os.ReadFile(i.ConfigPath())
	writeFile(t, i.ConfigPath(), string(after)+"; mine\n", 0o600)
	if v := d.Run(); len(v.Fixes) != 0 {
		t.Errorf("%+v", v.Fixes)
	}
	writeFile(t, i.ConfigPath(), string(after), 0o600)
	// Nor when supervisord couldn't start again.
	good := d.fixes.check
	d.fixes.check = func(context.Context, string, string, string, ...string) (string, bool, bool) {
		return "Error: x", false, true
	}
	if v := d.Run(); len(v.Fixes) != 0 {
		t.Errorf("offered although it would stay down: %+v", v.Fixes)
	}
	d.fixes.check = good
	// The test's socket doesn't go back to root, so the checks can't say it
	// worked, but the file does.
	d.startWait = time.Second
	if _, err := d.Fix("undo-conf", onlyFix(t, d.Run()).Key); err != nil {
		t.Fatal(err)
	}
	if now, _ := os.ReadFile(i.ConfigPath()); string(now) != string(before) {
		t.Error("supervisord.conf isn't what it was")
	}
}

func TestTakeoverDismissedOffersItAgain(t *testing.T) {
	conf, _ := downConf(t)
	bin, err := exec.LookPath("supervisord")
	if err != nil || testing.Short() {
		t.Skip("needs supervisord")
	}
	if out, err := exec.Command(bin, "-c", conf).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	sock := filepath.Join(filepath.Dir(conf), "dead.sock")
	for range 100 {
		if _, err := os.Stat(sock); err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Cleanup(func() {
		ps, _ := procs.List(context.Background())
		for _, s := range procs.Using(ps, conf, procs.Cwd) {
			_ = syscall.Kill(s.PID, syscall.SIGTERM)
		}
	})
	if err := os.Chmod(sock, 0); err != nil {
		t.Fatal(err)
	}
	d, _, _ := newDoctor(t, conf, "", nil)
	d.startWait = 10 * time.Second
	d.find = func() (string, string, error) { return bin, "4.2.5", nil }
	d.fixes.procs, d.fixes.root = procs.List, os.Getuid()
	d.fixes.systemJob = func(context.Context, int) (string, bool) { return "homebrew.mxcl.supervisor", true }
	answer := func(admin.Op) (admin.Result, error) { return admin.Result{}, admin.ErrDismissed }
	d.fixes.admin = adminFunc(func(o admin.Op) (admin.Result, error) { return answer(o) })
	v := d.Run()
	if len(v.Fixes) != 2 || v.Fixes[0].ID != fix.Takeover || v.Fixes[1].ID != fix.OpenSocket {
		t.Fatalf("%+v %+v", v.Fixes, v.Guide)
	}
	v, err = d.Fix("takeover", v.Fixes[0].Key)
	if err != nil || v.Failure == nil || v.Failure.Title != "Nothing was changed" || v.Failure.Commands == "" || len(v.Fixes) != 2 {
		t.Fatalf("%v %+v", err, v.Failure)
	}
	old := 0
	ps, _ := procs.List(context.Background())
	for _, s := range procs.Using(ps, conf, procs.Cwd) {
		old = s.PID
	}
	answer = func(admin.Op) (admin.Result, error) {
		_ = syscall.Kill(old, syscall.SIGTERM)
		return admin.Result{}, nil
	}
	v, err = d.Fix("takeover", v.Fixes[0].Key)
	if err != nil || v.Failure != nil || v.Situation != string(doctor.Ready) || !strings.Contains(v.Note, "runs as you") || len(v.Fixes) != 0 {
		t.Fatalf("%v %+v %+v", err, v, v.Failure)
	}
}

func TestOwnFolderPlan(t *testing.T) {
	i := supervisortest.Start(t)
	dir := filepath.Join(i.Dir(), "conf.d")
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, p := range []string{dir} {
			_ = os.Chmod(p, 0o700)
		}
		old, _ := filepath.Glob(dir + ".root-*")
		for _, p := range old {
			_ = os.Chmod(p, 0o700)
		}
	})
	d, _, _ := newDoctor(t, i.ConfigPath(), "", nil)
	d.fixes.procs = func(context.Context) ([]procs.Proc, error) {
		return []procs.Proc{{PID: 9, PPID: 1, UID: 0, Command: "supervisord -c " + i.ConfigPath()}}, nil
	}
	if v := d.Run(); v.Situation != string(doctor.NotWritable) || len(v.Fixes) != 0 {
		t.Fatalf("root's supervisord would run what this user puts there: %+v", v.Fixes)
	}
	d.fixes.procs = procs.List
	renames := d.fixes.renames
	d.fixes.renames = func() bool { return false }
	if v := d.Run(); len(v.Fixes) != 0 || v.FolderCommand == "" {
		t.Fatalf("offered where the folder can't be renamed: %+v, %q", v.Fixes, v.FolderCommand)
	}
	if d.fixes.renames = renames; !renames() {
		return
	}
	v, err := d.Fix("own-folder", onlyFix(t, d.Run()).Key)
	if err != nil || v.Situation != string(doctor.Ready) {
		t.Fatalf("%v %+v %+v", err, v, v.Failure)
	}
}
