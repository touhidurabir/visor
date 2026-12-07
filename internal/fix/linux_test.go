package fix

import (
	"context"
	"encoding/base64"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/touhidurabir/visor/internal/admin"
	"github.com/touhidurabir/visor/internal/apply"
	"github.com/touhidurabir/visor/internal/config"
	"github.com/touhidurabir/visor/internal/doctor"
	"github.com/touhidurabir/visor/internal/platform"
	"github.com/touhidurabir/visor/internal/procs"
)

const debianConf = "[unix_http_server]\nfile=/var/run/supervisor.sock\nchmod=0700\n\n[supervisord]\n"

var ubuntu = platform.Distro{ID: "ubuntu", Name: "Ubuntu", Family: platform.FamilyDebian}

func linux(sit doctor.Situation, change func(*LinuxFacts)) LinuxFacts {
	f := LinuxFacts{Situation: sit, Distro: ubuntu, D: config.Discovery{ConfigPath: "/etc/supervisor/supervisord.conf"}, Content: []byte(debianConf),
		User: "penny", UID: 1000, Unit: "supervisor", UnitKnown: true, Closed: true}
	if sit == doctor.Denied {
		f.Alive = []procs.Supervisord{{Proc: procs.Proc{PID: 77}}}
	}
	if change != nil {
		change(&f)
	}
	return f
}

func TestPlanLinux(t *testing.T) {
	p, g := PlanLinux(linux(doctor.NoSup, nil))
	if g != "" || p.ID != Setup || p.Badge != "Ubuntu" || len(p.Steps) != 3 || len(p.do) != 1 || p.Steps[0].Title != "Install it from Ubuntu’s software" ||
		!strings.Contains(p.Meta, "/bin/sh") || !strings.Contains(p.Commands, "apt-get install -y supervisor") || !strings.Contains(p.Commands, "chown=penny") {
		t.Errorf("setup: %+v %q", p, g)
	}
	p, g = PlanLinux(linux(doctor.Down, nil))
	if g != "" || p.ID != Start || p.Commands != "sudo systemctl enable --now supervisor" || !p.Steps[0].Admin {
		t.Errorf("start: %+v %q", p, g)
	}
	p, g = PlanLinux(linux(doctor.Denied, nil))
	if g != "" || p.ID != OpenSocket || p.File != "/etc/supervisor/supervisord.conf" || !strings.Contains(p.After, "[unix_http_server]\nchown=penny\n") ||
		strings.Contains(p.Commands, "systemctl restart") || !strings.Contains(p.Commands, "supervisorctl -c /etc/supervisor/supervisord.conf reload") {
		t.Errorf("open: %+v %q", p, g)
	}

	for name, c := range map[string]struct {
		f    LinuxFacts
		want Guide
	}{
		"Fedora isn't installed for":    {linux(doctor.NoSup, func(f *LinuxFacts) { f.Distro.Family = platform.FamilyFedora }), ""},
		"Arch":                          {linux(doctor.NoSup, func(f *LinuxFacts) { f.Distro.Family = platform.FamilyArch }), ""},
		"unknown":                       {linux(doctor.NoSup, func(f *LinuxFacts) { f.Distro = platform.Distro{} }), ""},
		"no systemd":                    {linux(doctor.Down, func(f *LinuxFacts) { f.UnitKnown = false }), ""},
		"a config of the person's":      {linux(doctor.Down, func(f *LinuxFacts) { f.D.ConfigPath = "/home/penny/s.conf" }), ""},
		"one runs already":              {linux(doctor.Down, func(f *LinuxFacts) { f.Alive = []procs.Supervisord{{}} }), GuideAliveOther},
		"programs left running":         {linux(doctor.Down, func(f *LinuxFacts) { f.Left = []procs.Left{{}} }), GuideLeftOther},
		"a config mistake":              {linux(doctor.Down, func(f *LinuxFacts) { f.Check = noCommand }), GuideConfig},
		"a mistake before the restart":  {linux(doctor.Denied, func(f *LinuxFacts) { f.Check = noCommand }), GuideConfig},
		"shared with a group":           {linux(doctor.Denied, func(f *LinuxFacts) { f.Content = []byte(strings.Replace(debianConf, "0700", "0770", 1)) }), ""},
		"others can write its folder":   {linux(doctor.Denied, func(f *LinuxFacts) { f.Closed = false }), ""},
		"not root's":                    {linux(doctor.Denied, func(f *LinuxFacts) { f.Alive[0].UID = 1001 }), ""},
		"two run":                       {linux(doctor.Denied, func(f *LinuxFacts) { f.Alive = append(f.Alive, f.Alive[0]) }), ""},
		"its config folder is the rest": {linux(doctor.NotWritable, nil), ""},
	} {
		if p, g := PlanLinux(c.f); p.ID != "" || g != c.want {
			t.Errorf("%s: %q %+v", name, g, p)
		}
	}
	if p, _ := PlanLinux(linux(doctor.NoSup, func(f *LinuxFacts) { f.User = `DOM\penny` })); !strings.Contains(p.Commands, "chown=1000") {
		t.Errorf("%s", p.Commands)
	}
	if _, g := PlanLinux(linux(doctor.Down, func(f *LinuxFacts) { f.D.ConfigPath, f.Unit = "/etc/supervisord.conf", "supervisord" })); g != "" {
		t.Errorf("Fedora's service can be started: %q", g)
	}
}

// One password for a setup of three steps: the script says which one it is
// at, and gives the old config back for the backup.
func TestOneAdminActionCoversSeveralSteps(t *testing.T) {
	p, _ := PlanLinux(linux(doctor.NoSup, nil))
	old := base64.StdEncoding.EncodeToString([]byte(debianConf))
	backups := apply.Backups{Dir: t.TempDir()}
	a := lineAdmin{"Reading package lists...", "VISOR-STEP:1", "VISOR-OLD:" + old, "VISOR-STEP:2", "Created symlink"}
	var e events
	r := Run(context.Background(), p, Env{Admin: a, Backups: backups}, e.add)
	if r.Err != nil || string(r.Kept) != debianConf || strings.Contains(r.Output, "VISOR-") || strings.Contains(r.Output, old) {
		t.Fatalf("%+v", r)
	}
	states := map[int]string{}
	shown := ""
	for _, ev := range e.all {
		states[ev.Step] = ev.State
		shown += ev.Output
	}
	if states[0] != "done" || states[1] != "done" || states[2] != "done" || strings.Contains(shown, "VISOR-") {
		t.Errorf("%v %q", states, shown)
	}
	if kept, _ := backups.List(admin.SetupConf); len(kept) != 1 {
		t.Errorf("backups: %v", kept)
	}
	// It stops at the step that failed.
	e = events{}
	r = Run(context.Background(), p, Env{Admin: failAdmin{lineAdmin{"VISOR-STEP:1"}, admin.CodeWrite}, Backups: backups}, e.add)
	if last := e.all[len(e.all)-1]; r.Step != "Let Visor in" || last.Step != 1 || last.State != "failed" {
		t.Errorf("%+v %+v", r, last)
	}
}

type lineAdmin []string

func (l lineAdmin) Run(_ context.Context, _ admin.Op, line func(string)) (admin.Result, error) {
	for _, s := range l {
		line(s)
	}
	return admin.Result{Output: strings.Join(l, "\n")}, nil
}

type failAdmin struct {
	lineAdmin
	code int
}

func (f failAdmin) Run(ctx context.Context, o admin.Op, line func(string)) (admin.Result, error) {
	r, err := f.lineAdmin.Run(ctx, o, line)
	r.Code = f.code
	return r, err
}

func TestExplainLinux(t *testing.T) {
	install := func(out string) Explanation {
		return Explain(Failure{Fix: Setup, Err: AdminError{"setup", admin.CodeInstall}, Output: out})
	}
	e := install("E: Could not get lock /var/lib/dpkg/lock-frontend. It is held by process 4120 (unattended-upgr)\nE: Unable to acquire the dpkg frontend lock")
	if e.Title != "Another program is installing software" || !strings.Contains(e.Why, "the system’s own updater is busy") || e.Do != "Wait for it to finish, then try again." {
		t.Errorf("%+v", e)
	}
	if e := install("E: Could not get lock /var/lib/dpkg/lock-frontend. It is held by process 9 (apt)"); !strings.Contains(e.Why, "and apt is busy") {
		t.Errorf("%+v", e)
	}
	if e := install("E: Unable to locate package supervisor"); !strings.Contains(e.Why, "universe") || e.Commands == "" {
		t.Errorf("%+v", e)
	}
	if e := install("Err:1 http://x noble InRelease\n  Temporary failure resolving 'archive.ubuntu.com'\nE: Unable to locate package supervisor"); e.Title != "The package couldn’t be downloaded" {
		t.Errorf("%+v", e)
	}
	if e := install("strange"); e.Title != "The install didn’t work" || e.Details == "" {
		t.Errorf("%+v", e)
	}
	// Installed, but it doesn't start: both, with the reason from the journal.
	e = Explain(Failure{Fix: Setup, Err: AdminError{"setup", admin.CodeGone}, Journal: "Started supervisor.service\n" + noCommand})
	if !strings.Contains(e.What, "is installed, but it didn’t start") || !strings.Contains(e.Why, "has no command") || e.Action != OpenConfig {
		t.Errorf("%+v", e)
	}
	e = Explain(Failure{Fix: OpenSocket, Err: AdminError{"change-conf", admin.CodeUndone}})
	if !strings.Contains(e.What, "put the old supervisord.conf back") {
		t.Errorf("%+v", e)
	}
	e = Explain(Failure{Fix: Start, Err: AdminError{"start-unit", admin.CodeGone}, Journal: noCommand})
	if e.Action != OpenConfig {
		t.Errorf("%+v", e)
	}
}

func TestJournalAndUnitOfNothing(t *testing.T) {
	if os.Getenv("CI") == "" && UnitKnown(context.Background(), "visor-has-no-such-unit") {
		t.Error("a unit nobody has")
	}
	_ = Journal(context.Background(), "visor-has-no-such-unit", time.Now()) // never panics, with or without systemd
}
