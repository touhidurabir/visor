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
