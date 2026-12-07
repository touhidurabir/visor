package app

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/touhidurabir/visor/internal/settings"
	"github.com/touhidurabir/visor/internal/supervisor/supervisortest"
)

// remoteOnly is the settings of someone who uses remote servers only.
func remoteOnly(conf string) settings.Settings {
	s := settings.Defaults()
	s.Onboarded, s.RemoteOnly, s.ConfigPath = true, true, conf
	return s
}

func TestRemoteOnlyLeavesADeadSupervisordAlone(t *testing.T) {
	for name, conf := range map[string]string{
		"stopped":   deadConf(t),
		"no config": filepath.Join(t.TempDir(), "gone.conf"),
	} {
		t.Run(name, func(t *testing.T) {
			rt, _ := newRuntimeWith(t, RuntimeOptions{Settings: remoteOnly(conf)})
			sv := rt.Overview().Server
			if !sv.NotSetUp || sv.Reachable || sv.Health != "unknown" || sv.Error != ErrNotSetUp.Error() {
				t.Errorf("server = %+v, want not set up with unknown health", sv)
			}
			if rt.mon != nil {
				t.Error("a monitor polls a supervisord that isn't set up")
			}
			if _, err := rt.conn(); !errors.Is(err, ErrNotSetUp) {
				t.Errorf("an action gets %v, want ErrNotSetUp", err)
			}
			if !rt.Settings().RemoteOnly {
				t.Error("remote only was turned off with no supervisord")
			}
		})
	}
}

func TestRemoteOnlyTurnsOffWhenSupervisordAnswers(t *testing.T) {
	inst := supervisortest.Start(t, supervisortest.Sleeper)
	stateDir := t.TempDir()
	start := remoteOnly(confOf(inst))
	if err := settings.Save(stateDir, start); err != nil {
		t.Fatal(err)
	}
	rt, _ := newRuntimeWith(t, RuntimeOptions{StateDir: stateDir, Settings: start})
	ov := waitOverview(t, NewServerService(rt), 5*time.Second, "reachable", func(ov OverviewView) bool { return ov.Server.Reachable })
	if ov.Server.NotSetUp || ov.Server.Error != "" {
		t.Errorf("server = %+v", ov.Server)
	}
	if rt.Settings().RemoteOnly {
		t.Error("remote only is still in use")
	}
	if saved, err := settings.Load(stateDir); err != nil || saved.RemoteOnly || !saved.Onboarded {
		t.Errorf("saved = %+v, %v; want onboarded and not remote only", saved, err)
	}
}

// A supervisord that accepts and never answers holds the launch up for
// localProbeWait, not for good.
func TestRemoteOnlyProbeIsBounded(t *testing.T) {
	dir := shortDir(t)
	ln, err := net.Listen("unix", filepath.Join(dir, "s.sock"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	conf := filepath.Join(dir, "supervisord.conf")
	if err := os.WriteFile(conf, []byte("[unix_http_server]\nfile="+dir+"/s.sock\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	rt, _ := newRuntimeWith(t, RuntimeOptions{Settings: remoteOnly(conf)})
	if took := time.Since(began); took > localProbeWait+2*time.Second {
		t.Errorf("starting took %v", took)
	}
	if !rt.Overview().Server.NotSetUp {
		t.Errorf("server = %+v, want not set up", rt.Overview().Server)
	}
}

// The Settings page saves the whole settings from its own copy.
func TestSaveKeepsRemoteOnly(t *testing.T) {
	stateDir := t.TempDir()
	rt, _ := newRuntimeWith(t, RuntimeOptions{StateDir: stateDir, Settings: remoteOnly(deadConf(t))})
	svc := NewSettingsService(rt, stateDir, "", nil, nil)
	if _, err := svc.Save(settings.Defaults()); err != nil {
		t.Fatal(err)
	}
	if !rt.Settings().RemoteOnly {
		t.Error("in use: remote only was lost")
	}
	if saved, _ := settings.Load(stateDir); !saved.RemoteOnly {
		t.Error("saved: remote only was lost")
	}
}

// Someone who set this computer up still hears that it broke.
func TestNotRemoteOnlyStaysAnError(t *testing.T) {
	s := settings.Defaults()
	s.ConfigPath = deadConf(t)
	rt, _ := newRuntimeWith(t, RuntimeOptions{Settings: s, Interval: 30 * time.Millisecond})
	ov := waitOverview(t, NewServerService(rt), 5*time.Second, "an error", func(ov OverviewView) bool { return ov.Server.Health == "error" })
	if ov.Server.NotSetUp {
		t.Error("a stopped supervisord reads as not set up")
	}
}

// doctorOn is a DoctorService over a fast-polling Runtime on conf.
func doctorOn(t *testing.T, start settings.Settings) (*DoctorService, *Runtime, string) {
	t.Helper()
	stateDir := t.TempDir()
	rt, _ := newRuntimeWith(t, RuntimeOptions{StateDir: stateDir, Settings: start, Interval: 30 * time.Millisecond})
	d := NewDoctorService(rt, NewSettingsService(rt, stateDir, "", nil, nil), nil)
	d.find = func() (string, string, error) { return "/opt/homebrew/bin/supervisord", "4.2.5", nil }
	d.moved = func() bool { return true }
	d.brewAt = func(string) string { return "" }
	return d, rt, stateDir
}

func firstRun(conf string) settings.Settings {
	s := settings.Defaults()
	s.ConfigPath = conf
	return s
}

func TestFinishRemoteFinishesSetup(t *testing.T) {
	start := firstRun(deadConf(t))
	start.Notify.Enabled = false
	d, rt, stateDir := doctorOn(t, start)
	if err := d.FinishRemote(); err != nil {
		t.Fatal(err)
	}
	if saved, err := settings.Load(stateDir); err != nil || !saved.Onboarded || !saved.RemoteOnly || saved.Notify.Enabled {
		t.Errorf("saved = %+v, %v; want onboarded, remote only, notifications as they were", saved, err)
	}
	if sv := rt.Overview().Server; !sv.NotSetUp {
		t.Errorf("server = %+v, want not set up", sv)
	}
}

// First-run Doctor polls a stopped supervisord long enough to open an issue
// and a notification. Choosing remote servers only takes both away.
func TestFinishRemoteClearsTheAlarm(t *testing.T) {
	d, rt, stateDir := doctorOn(t, firstRun(deadConf(t)))
	waitOverview(t, NewServerService(rt), 5*time.Second, "an open issue", func(ov OverviewView) bool { return ov.Stats.OpenIssues == 1 })
	if notificationsView(rt.inbox).Unread == 0 {
		t.Fatal("no unread notification to clear")
	}
	if err := d.FinishRemote(); err != nil {
		t.Fatal(err)
	}
	if n := rt.Overview().Stats.OpenIssues; n != 0 {
		t.Errorf("%d issues still open", n)
	}
	if n := notificationsView(rt.inbox).Unread; n != 0 {
		t.Errorf("%d notifications still unread", n)
	}
	rt.Stop()
	again, _ := newRuntimeWith(t, RuntimeOptions{StateDir: stateDir, Settings: rt.Settings()})
	if n := again.Overview().Stats.OpenIssues; n != 0 {
		t.Errorf("%d issues open after a relaunch", n)
	}
}

// Connect to a Server… in a menu also finishes setup, whatever Doctor found.
func TestFinishRemoteKeepsAWorkingSupervisord(t *testing.T) {
	inst := supervisortest.Start(t, supervisortest.Program{Name: "broken", Command: "sh -c 'exit 1'", Extra: map[string]string{"startretries": "0"}})
	d, rt, _ := doctorOn(t, firstRun(confOf(inst)))
	svc := NewServerService(rt)
	waitOverview(t, svc, 15*time.Second, "an open issue", func(ov OverviewView) bool { return ov.Stats.OpenIssues > 0 })
	if err := d.FinishRemote(); err != nil {
		t.Fatal(err)
	}
	if s := rt.Settings(); !s.Onboarded || s.RemoteOnly {
		t.Errorf("settings = %+v, want onboarded and not remote only", s)
	}
	ov := waitOverview(t, svc, 5*time.Second, "reachable", func(ov OverviewView) bool { return ov.Server.Reachable })
	if ov.Server.NotSetUp || ov.Stats.OpenIssues == 0 {
		t.Errorf("server = %+v, %d open issues; want it working with its issue", ov.Server, ov.Stats.OpenIssues)
	}
}

func TestDoctorRunTurnsThisComputerOn(t *testing.T) {
	inst := supervisortest.Start(t, supervisortest.Sleeper)
	conf := filepath.Join(t.TempDir(), "supervisord.conf")
	d, rt, _ := doctorOn(t, remoteOnly(conf))
	if v := d.Run(); v.Situation != "noconf" || !rt.Settings().RemoteOnly {
		t.Fatalf("before: %s, remote only %v", v.Situation, rt.Settings().RemoteOnly)
	}
	b, err := os.ReadFile(confOf(inst))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(conf, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if v := d.Run(); v.Situation != "ready" && v.Situation != "notwritable" {
		t.Fatalf("situation = %s", v.Situation)
	}
	if sv := rt.Overview().Server; !sv.Reachable || sv.NotSetUp || rt.Settings().RemoteOnly {
		t.Errorf("server = %+v, remote only %v; want this computer on", sv, rt.Settings().RemoteOnly)
	}
}

// The Settings or MCP page may save while Visor asks supervisord: turning
// this computer on changes that one setting in the file, and puts back no
// older MCP access.
func TestRemoteOnlyTurningOffKeepsWhatWasSavedMeanwhile(t *testing.T) {
	inst := supervisortest.Start(t, supervisortest.Sleeper)
	stateDir := t.TempDir()
	start := remoteOnly(confOf(inst))
	start.MCP.Enabled = true
	newer := start
	newer.MCP.Enabled = false // saved after the Runtime took its copy
	if err := settings.Save(stateDir, newer); err != nil {
		t.Fatal(err)
	}
	newRuntimeWith(t, RuntimeOptions{StateDir: stateDir, Settings: start})
	if saved, err := settings.Load(stateDir); err != nil || saved.RemoteOnly || saved.MCP.Enabled {
		t.Errorf("saved: remote only %v, MCP on %v, %v; want both off", saved.RemoteOnly, saved.MCP.Enabled, err)
	}
}

// Only first-run setup may put this computer aside: later it would silence
// someone who uses its supervisord.
func TestFinishRemoteOnlyDuringSetup(t *testing.T) {
	start := firstRun(deadConf(t))
	start.Onboarded = true
	d, rt, _ := doctorOn(t, start)
	waitOverview(t, NewServerService(rt), 5*time.Second, "an open issue", func(ov OverviewView) bool { return ov.Stats.OpenIssues == 1 })
	if err := d.FinishRemote(); err != nil {
		t.Fatal(err)
	}
	if ov := rt.Overview(); rt.Settings().RemoteOnly || ov.Server.NotSetUp || ov.Stats.OpenIssues != 1 {
		t.Errorf("remote only %v, server %+v, %d open issues; want nothing changed", rt.Settings().RemoteOnly, ov.Server, ov.Stats.OpenIssues)
	}
}

// A notification only navigates: its route can't carry a server to connect to.
func TestNotificationRouteHasNoQuery(t *testing.T) {
	for route, want := range map[string]string{
		"#/s/s0123456789/issues":         "#/s/s0123456789/issues",
		"#/servers?connect=s0123456789":  "",
		"https://example.com/#/settings": "",
	} {
		if got := routeOf(map[string]any{"route": route}); got != want {
			t.Errorf("routeOf(%q) = %q, want %q", route, got, want)
		}
	}
}
