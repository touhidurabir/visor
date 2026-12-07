package fix

import (
	"context"
	"errors"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/touhidurabir/visor/internal/admin"
	"github.com/touhidurabir/visor/internal/apply"
	"github.com/touhidurabir/visor/internal/config"
	"github.com/touhidurabir/visor/internal/doctor"
	"github.com/touhidurabir/visor/internal/platform"
	"github.com/touhidurabir/visor/internal/procs"
)

// LinuxFacts are what the fixes for the system's own supervisord depend on.
type LinuxFacts struct {
	Situation doctor.Situation
	Distro    platform.Distro
	D         config.Discovery
	Inv       config.Inventory
	Content   []byte // supervisord.conf
	User      string
	UID       int
	Unit      string // the distro's name for the service
	UnitKnown bool   // systemd has it
	Alive     []procs.Supervisord
	Left      []procs.Left
	Check     string // what supervisord's parser says is wrong
	Unchecked string // why the parser couldn't be asked, "" when it was
	// Closed: supervisord.conf and all folders above it are root's alone.
	Closed bool
	Root   int // root's user number; the tester's in tests
}

// distroName is the distro as its own people call it.
func (f LinuxFacts) distroName() string {
	if f.Distro.Name != "" {
		return f.Distro.Name
	}
	return "your system"
}

// asks says what the password window is about: polkit's own words only name
// the shell.
func (f LinuxFacts) asks() string {
	return "Your system asks for your password to run /bin/sh. That’s Visor, and it never sees the password."
}

const rootWarning = "supervisord runs as the administrator here, so its programs can too. Any program you run could use it that way. Only you get access."

// userArg is the user as chown= and the scripts take it.
func (f LinuxFacts) userArg() string {
	// The same rule as the config's own change, on a config of one line.
	next, err := config.OpenSocket([]byte("[unix_http_server]\n"), f.UID, f.User)
	if err != nil {
		return itoa(f.UID)
	}
	_, v, _ := strings.Cut(strings.TrimSpace(string(next)), "chown=")
	return v
}

// PlanLinux picks the fix for the system's own supervisord, or the guide
// that says what is in the way. Both are empty where only the commands
// help.
func PlanLinux(f LinuxFacts) (Plan, Guide) {
	if f.Situation == doctor.NoSup {
		return planLinuxSetup(f)
	}
	if !doctor.SystemConfig(f.D.ConfigPath) && f.Root == 0 || !f.UnitKnown {
		return Plan{}, ""
	}
	switch f.Situation {
	case doctor.Down:
		return planLinuxStart(f)
	case doctor.Denied:
		return planLinuxOpen(f)
	}
	return Plan{}, ""
}

func planLinuxSetup(f LinuxFacts) (Plan, Guide) {
	op, err := admin.Setup(f.Distro.Family, f.userArg())
	if err != nil {
		return Plan{}, "" // a distro whose commands Visor only shows
	}
	if len(f.Alive) > 0 {
		return Plan{}, GuideAliveOther
	}
	p := Plan{ID: Setup, Title: "Set up supervisord", Button: "Set up supervisord", Badge: f.Distro.Name, Meta: f.asks(), Warnings: []string{rootWarning}, Commands: op.Shown()}
	p.add(Step{Title: "Install it from " + f.distroName() + "’s software", Detail: "The supervisor package", Admin: true}, asAdmin{Op: op, Conf: admin.SetupConf})
	p.more(Step{Title: "Let Visor in", Detail: "Adds one line to supervisord.conf, after keeping a copy: chown=" + f.userArg(), Admin: true})
	p.more(Step{Title: "Start it, now and at every start", Admin: true})
	return p.seal(), ""
}

func planLinuxStart(f LinuxFacts) (Plan, Guide) {
	if len(f.Alive) > 0 {
		return Plan{}, GuideAliveOther
	}
	if len(f.Left) > 0 {
		return Plan{}, GuideLeftOther
	}
	if f.Check != "" {
		return Plan{}, GuideConfig
	}
	if !f.Closed {
		return Plan{}, "" // the script would refuse it, after the password
	}
	op, err := admin.StartUnit(f.Unit, f.D.ConfigPath)
	if err != nil {
		return Plan{}, ""
	}
	p := Plan{ID: Start, Title: "Start supervisord", Button: "Start supervisord", Meta: f.asks(), Commands: op.Shown()}
	p.add(Step{Title: "Start it, now and at every start", Detail: "It is " + f.distroName() + "’s own service, " + f.Unit, Admin: true}, asAdmin{Op: op})
	return p.seal(), ""
}

func planLinuxOpen(f LinuxFacts) (Plan, Guide) {
	alive := slices.DeleteFunc(slices.Clone(f.Alive), func(s procs.Supervisord) bool { return s.Guess })
	if len(alive) != 1 || alive[0].UID != f.Root || !f.Closed {
		return Plan{}, ""
	}
	next, err := config.OpenSocket(f.Content, f.UID, f.User)
	if err != nil {
		return Plan{}, "" // open to others already: that stays, and the commands show how to join
	}
	if f.Check != "" {
		return Plan{}, GuideConfig
	}
	if f.Unchecked != "" {
		return Plan{}, GuideUnchecked
	}
	op, err := admin.ChangeConf(f.D.ConfigPath, next, apply.Hash(f.Content), f.Unit, StopTime(f.Inv))
	if err != nil {
		return Plan{}, ""
	}
	restart := "Your programs restart too"
	if n := processes(f.Inv); n == 1 {
		restart = "Your program restarts too"
	} else if n > 0 {
		restart = yourPrograms(n) + " restart too"
	}
	p := Plan{ID: OpenSocket, Title: "Let Visor in", Button: "Change it and restart", Meta: f.asks(), Warnings: []string{rootWarning},
		File: f.D.ConfigPath, Before: string(f.Content), After: string(next)}
	if w := slowPrograms(f.Inv); w != "" {
		p.Warnings = append(p.Warnings, w)
	}
	p.add(Step{Title: "Change supervisord.conf", Detail: "The file as it is now is kept, and put back if supervisord doesn’t start with the change", Admin: true},
		sequence{keepConf{f.D.ConfigPath, string(f.Content)}, asAdmin{Op: op, Conf: f.D.ConfigPath}})
	p.more(Step{Title: "Restart supervisord", Detail: restart, Admin: true})
	p.Commands = "# add under [unix_http_server] in " + oneLine(f.D.ConfigPath) + "\n" + addedLine(f.Content, next) + "\n" + op.Shown()
	return p.seal(), ""
}

// PlanLinuxUndoConf puts supervisord.conf back as it was before Visor was
// let in.
func PlanLinuxUndoConf(conf, before, after, unit string, stopWait time.Duration) (Plan, error) {
	op, err := admin.ChangeConf(conf, []byte(before), apply.Hash([]byte(after)), unit, stopWait)
	if err != nil {
		return Plan{}, err
	}
	p := Plan{ID: UndoConf, Title: "Put supervisord.conf back", Button: "Put it back", Meta: LinuxFacts{}.asks(),
		Warnings: []string{"Your programs restart. Visor can’t reach supervisord afterwards."}, File: conf, Before: after, After: before,
		Commands: "# take the chown= line out of " + oneLine(conf) + " again\n" + op.Shown()}
	p.add(Step{Title: "Put the old file back", Admin: true}, asAdmin{Op: op, Conf: conf})
	p.more(Step{Title: "Restart supervisord", Admin: true})
	return p.seal(), nil
}

// keepConf puts a copy of the file among Visor's backups before the
// administrator changes it.
type keepConf struct{ Conf, Content string }

func (k keepConf) run(_ context.Context, r *runner) error {
	_, err := r.Backups.Keep(k.Conf, []byte(k.Content))
	return err
}

// UnitKnown reports whether systemd has the service.
func UnitKnown(ctx context.Context, unit string) bool {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, "systemctl", "cat", "--no-pager", unit).Run() == nil
}

// Journal is what the service said since a moment, "" when this user may not read
// it. An administrator of the computer usually may.
func Journal(ctx context.Context, unit string, since time.Time) string {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "journalctl", "-u", unit, "--since", "@"+strconv.FormatInt(since.Unix()-1, 10), "-n", "20", "--no-pager", "-o", "cat").Output()
	if err != nil || strings.HasPrefix(string(out), "-- No entries") {
		return ""
	}
	return string(out)
}

// installed tells an install that worked from one that didn't, when
// supervisord doesn't run afterwards.
func installed(err error) bool {
	var ae AdminError
	return errors.As(err, &ae) && ae.Op == "setup" && (ae.Code == admin.CodeGone || ae.Code == admin.CodeUndone || ae.Code == admin.CodeSlow)
}
