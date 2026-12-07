package app

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/touhidurabir/visor/internal/doctor"
	"github.com/touhidurabir/visor/internal/fix"
	"github.com/touhidurabir/visor/internal/procs"
	"github.com/touhidurabir/visor/internal/remote"
	"github.com/touhidurabir/visor/internal/remote/remotetest"
	"github.com/touhidurabir/visor/internal/settings"
)

// fixServer is a server with a stand-in sudo, whose password is "sudopw",
// and a stand-in systemd, whose supervisor service runs conf.
type fixServer struct {
	svc        *RemoteService
	hub        *Hub
	k          *settings.MemoryKeychain
	state, bin string
	conf       string
	id         string
}

// tries is how often sudo was asked for a password.
func (f *fixServer) tries() int {
	b, _ := os.ReadFile(filepath.Join(f.bin, "sudo.log"))
	return strings.Count(string(b), "run")
}

func (f *fixServer) calls() string {
	b, _ := os.ReadFile(filepath.Join(f.bin, "calls"))
	return string(b)
}

func newFixServer(t *testing.T, change func(*settings.Server)) *fixServer {
	t.Helper()
	sup, err := exec.LookPath("supervisord")
	if err != nil || testing.Short() {
		t.Skip("needs supervisord")
	}
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not installed")
	}
	noSSHConfig(t)
	conf, _ := downConf(t)
	f := &fixServer{bin: t.TempDir(), state: t.TempDir(), conf: conf, k: &settings.MemoryKeychain{}}
	proc := filepath.Join(f.bin, "proc")
	// The stand-in opens the socket the test shut, as root could.
	sock := filepath.Join(filepath.Dir(conf), "dead.sock")
	for name, body := range map[string]string{
		"sudo": "#!/bin/sh\necho run >> " + f.bin + "/sudo.log\nprintf '[visor-sudo]' >&2\nread -r pw\nif [ \"$pw\" != sudopw ]; then echo 'Sorry, try again.' >&2; printf '[visor-sudo]' >&2; read -r pw; exit 1; fi\n" +
			"chmod 700 " + sock + " 2>/dev/null\nwhile [ $# -gt 0 ]; do case $1 in --) shift; break ;; -p|-u) shift 2 ;; -*) shift ;; *) break ;; esac; done\nexec \"$@\"\n",
		"systemctl":  "#!/bin/sh\necho \"$*\" >> " + f.bin + "/calls\ncase $1 in\ncat) [ \"$3\" = supervisor ] ;;\nis-active) if [ -S " + sock + " ]; then echo active; else echo failed; exit 3; fi ;;\n--no-ask-password) " + sup + " -c " + conf + " > " + f.bin + "/journal 2>&1 ;;\nesac\n",
		"journalctl": "#!/bin/sh\ncat " + f.bin + "/journal 2>/dev/null\n",
	} {
		writeFile(t, filepath.Join(f.bin, name), body, 0o755)
	}
	if err := os.MkdirAll(proc, 0o755); err != nil {
		t.Fatal(err)
	}
	old := systemdRuns
	systemdRuns = f.bin
	t.Cleanup(func() { systemdRuns = old })
	t.Cleanup(func() {
		ps, _ := procs.List(context.Background())
		for _, s := range procs.Using(ps, conf, procs.Cwd) {
			_ = syscall.Kill(s.PID, syscall.SIGTERM)
		}
	})
	ssh := remotetest.Start(t, remotetest.Options{Password: "pw", Env: []string{"PATH=" + f.bin + ":" + os.Getenv("PATH"), "VISOR_BRIDGE_BIN=" + f.bin, "VISOR_BRIDGE_PROC=" + proc}})
	hk := remote.HostKeys{VisorFile: filepath.Join(f.state, "known_hosts")}
	if err := hk.Trust(ssh.Host, ssh.Port, ssh.HostKey); err != nil {
		t.Fatal(err)
	}
	prefs := settings.Defaults()
	f.hub = NewHub(NewRuntime(RuntimeOptions{ConfigPath: "/nonexistent/supervisord.conf", StateDir: f.state}), HubOptions{StateDir: f.state, Keychain: f.k, HostKeys: hk, Settings: func() settings.Settings { return prefs }})
	if err := f.hub.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.hub.Shutdown() })
	f.svc = NewRemoteService(f.hub, f.state, f.k, hk, func() settings.Settings { return prefs })
	sv := settings.Server{Name: "web-1", Host: ssh.Host, Port: ssh.Port, User: "visor", ConfigPath: conf}
	if change != nil {
		change(&sv)
	}
	in := ServerInput{Server: sv, Password: SecretInput{Value: "pw"}}
	if sv.UseSudo {
		in.SudoPassword.Value = "sudopw"
	}
	saved, err := f.svc.Save(in)
	if err != nil {
		t.Fatal(err)
	}
	f.id = saved.ID
	return f
}

func withSudo(s *settings.Server) { s.UseSudo, s.SudoPassword = true, settings.SudoOwn }

func (f *fixServer) startClosed(t *testing.T) {
	t.Helper()
	if out, err := exec.Command("supervisord", "-c", f.conf).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	sock := filepath.Join(filepath.Dir(f.conf), "dead.sock")
	for range 100 {
		if _, err := os.Stat(sock); err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err := os.Chmod(sock, 0); err != nil {
		t.Fatal(err)
	}
}

func TestEnableSudo(t *testing.T) {
	f := newFixServer(t, nil)
	f.startClosed(t)
	rep, err := f.svc.Recheck(f.id)
	if err != nil || rowOf(rep, "socket").Action != doctor.ActUseSudo {
		t.Fatalf("%v %+v", err, rep.Rows)
	}

	// A wrong password: asked once, nothing kept.
	rep, err = f.svc.EnableSudo(f.id, settings.SudoOwn, "wrong")
	if err != nil || rowOf(rep, "sudo").Status != doctor.RowError || rowOf(rep, "sudo").Action != doctor.ActUseSudo || f.tries() != 1 {
		t.Fatalf("%v, %d tries, %+v", err, f.tries(), rep.Rows)
	}
	if sv, _ := f.svc.find(f.id); sv.UseSudo {
		t.Error("Use sudo is on although sudo said no")
	}
	if v, _ := settings.ServerSecret(f.k, f.id, settings.SecretSudo); v != "" {
		t.Error("the wrong password was kept")
	}

	rep, err = f.svc.EnableSudo(f.id, settings.SudoOwn, "sudopw")
	if err != nil || rep.Blocked || rowOf(rep, "socket").Status != doctor.RowOK || f.tries() != 2 {
		t.Fatalf("%v, %d tries, %+v", err, f.tries(), rep.Rows)
	}
	if sv, _ := f.svc.find(f.id); !sv.UseSudo || sv.SudoPassword != settings.SudoOwn {
		t.Errorf("%+v", sv)
	}
	if v, _ := settings.ServerSecret(f.k, f.id, settings.SecretSudo); v != "sudopw" {
		t.Error("the password isn't saved")
	}

	if _, err := f.svc.EnableSudo(f.id, "root", "x"); err == nil {
		t.Error("a kind nobody knows")
	}
	if _, err := f.svc.EnableSudo(f.id, settings.SudoOwn, ""); err == nil {
		t.Error("no password")
	}
}

// Connected without saving: Use sudo works in the open tab, and nothing
// reaches servers.json or the Keychain.
func TestEnableSudoUnsaved(t *testing.T) {
	f := newFixServer(t, nil)
	if out, err := exec.Command("supervisord", "-c", f.conf).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	sv, _ := f.svc.find(f.id)
	if err := f.svc.Delete(f.id); err != nil {
		t.Fatal(err)
	}
	var ov OpenView
	var err error
	for range 40 { // it needs a moment to listen
		if ov, err = f.svc.ConnectOnce(ServerInput{Server: sv, Password: SecretInput{Value: "pw"}}); err == nil && ov.Overview != nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err != nil || ov.Overview == nil {
		t.Fatalf("%v %+v", err, ov)
	}
	id := ov.Overview.Host.ID
	if rep, err := f.svc.EnableSudo(id, settings.SudoOwn, "sudopw"); err != nil || !sudoWorks(rep) {
		t.Fatalf("%v %+v", err, rep.Rows)
	}
	tab, err := f.hub.Tab(id)
	if err != nil {
		t.Fatal(err)
	}
	waitOverview(t, tab.Server, 10*time.Second, "reconnected through sudo", func(v OverviewView) bool { return v.Host.Via == "sudo" })
	if raw, _ := os.ReadFile(filepath.Join(f.state, "servers.json")); strings.Contains(string(raw), id) {
		t.Errorf("servers.json has it: %s", raw)
	}
	if v, _ := settings.ServerSecret(f.k, id, settings.SecretSudo); v != "" {
		t.Error("the sudo password went to the Keychain")
	}
}

func TestStartSupervisordOnAServer(t *testing.T) {
	f := newFixServer(t, withSudo)
	if _, err := f.svc.StartSupervisord(f.id); !errors.Is(err, errNotShown) {
		t.Fatalf("started what nobody was shown: %v", err)
	}
	rep, err := f.svc.Recheck(f.id)
	if err != nil || rowOf(rep, "socket").Action != doctor.ActStart {
		t.Fatalf("%v %+v", err, rep.Rows)
	}
	// Two clicks at once: one start.
	var wg sync.WaitGroup
	errs := make([]error, 2)
	reps := make([]ReportView, 2)
	for i := range errs {
		wg.Go(func() { reps[i], errs[i] = f.svc.StartSupervisord(f.id) })
	}
	wg.Wait()
	if strings.Count(f.calls(), " start supervisor") != 1 || errors.Is(errs[0], errServerBusy) == errors.Is(errs[1], errServerBusy) {
		t.Fatalf("%v\n%s", errs, f.calls())
	}
	rep = reps[0]
	if errs[0] != nil {
		rep = reps[1]
	}
	if rep.Blocked || len(rep.Failures) != 0 || rowOf(rep, "socket").Status != doctor.RowOK {
		t.Errorf("%+v", rep)
	}
}

func TestStartSupervisordExplainsFromTheJournal(t *testing.T) {
	f := newFixServer(t, withSudo)
	writeFile(t, filepath.Join(filepath.Dir(f.conf), "conf.d", "q.ini"), "[program:q]\nautostart=true\n", 0o600)
	if _, err := f.svc.Recheck(f.id); err != nil {
		t.Fatal(err)
	}
	rep, err := f.svc.StartSupervisord(f.id)
	e := rep.Failures["socket"]
	if err != nil || !strings.Contains(e.Why, "“q” has no command") || e.Action != fix.Retry || e.Arg != "" || !strings.Contains(e.Details, "does not specify a command") {
		t.Fatalf("%v %+v", err, e)
	}
}

func TestServerFixesAreRefused(t *testing.T) {
	f := newFixServer(t, func(s *settings.Server) { withSudo(s); s.ReadOnly = true })
	if _, err := f.svc.Recheck(f.id); err != nil {
		t.Fatal(err)
	}
	for name, do := range map[string]func(string) (ReportView, error){"start": f.svc.StartSupervisord, "create": f.svc.CreateFolder} {
		if _, err := do(f.id); !errors.Is(err, ErrServerReadOnly) {
			t.Errorf("%s on a Read only server: %v", name, err)
		}
	}
	if f.calls() != "" {
		t.Errorf("the server was asked: %s", f.calls())
	}

	f = newFixServer(t, nil) // no sudo
	if _, err := f.svc.Recheck(f.id); err != nil {
		t.Fatal(err)
	}
	for name, do := range map[string]func(string) (ReportView, error){"start": f.svc.StartSupervisord, "create": f.svc.CreateFolder} {
		if _, err := do(f.id); !errors.Is(err, errSudoFirst) {
			t.Errorf("%s without sudo: %v", name, err)
		}
	}
	if f.calls() != "" {
		t.Errorf("the server was asked: %s", f.calls())
	}
}

func TestCreateFolderOnAServer(t *testing.T) {
	f := newFixServer(t, withSudo)
	// On a Mac the test's own folder is below a link, which the helper
	// refuses. So the config names the folder by its real path.
	real, err := filepath.EvalSymlinks(filepath.Dir(f.conf))
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(real, "conf.d")
	body, _ := os.ReadFile(f.conf)
	writeFile(t, f.conf, strings.Replace(string(body), "files="+filepath.Dir(f.conf), "files="+real, 1), 0o600)
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	rep, err := f.svc.Recheck(f.id)
	if err != nil || rowOf(rep, "write").Action != doctor.ActCreate || rep.IncludeDir != dir {
		t.Fatalf("%v %+v", err, rep)
	}
	// The config names another folder by now: the person saw this one.
	now, _ := os.ReadFile(f.conf)
	writeFile(t, f.conf, strings.Replace(string(now), dir, real+"/other", 1), 0o600)
	if _, err := f.svc.CreateFolder(f.id); !errors.Is(err, errNotShown) {
		t.Errorf("%v", err)
	}
	writeFile(t, f.conf, string(now), 0o600)
	if rep, err = f.svc.CreateFolder(f.id); err != nil || rowOf(rep, "write").Status != doctor.RowOK {
		t.Fatalf("%v %+v", err, rowOf(rep, "write"))
	}
	if fi, err := os.Stat(dir); err != nil || fi.Mode().Perm() != 0o755 {
		t.Errorf("%v %v", err, fi)
	}
}

func TestServerDiagnoseHasNoActions(t *testing.T) {
	r := ReportView{Rows: []doctor.ReportRow{{ID: "socket", Action: doctor.ActStart}}, Failures: map[string]fix.Explanation{"socket": {}}}
	if ai := r.forAI(); ai.Rows[0].Action != "" || ai.Failures != nil || r.Rows[0].Action == "" {
		t.Errorf("%+v %+v", ai, r)
	}
}
