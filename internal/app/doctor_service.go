package app

import (
	"errors"
	"fmt"
	"os"
	"os/user"
	"strings"
	"sync"
	"time"

	"github.com/touhidurabir/visor/internal/config"
	"github.com/touhidurabir/visor/internal/doctor"
	"github.com/touhidurabir/visor/internal/fix"
	"github.com/touhidurabir/visor/internal/platform"
	"github.com/touhidurabir/visor/internal/procs"
	"github.com/touhidurabir/visor/internal/settings"
)

// DoctorView is what the Doctor screen shows: the five checks, the
// situation the first failing one leads to, and what first-run setup needs.
type DoctorView struct {
	Steps      []doctor.Step
	Situation  string // doctor.Situation
	Version    string
	Processes  int
	Configs    int
	ConfigPath string
	IncludeDir string
	// IncludeMissing: IncludeDir doesn't exist yet.
	IncludeMissing bool
	// FolderCommand makes the config folder and its configs this user's
	// (macOS; "" when that wouldn't be safe).
	FolderCommand string
	Overridden    bool     // VISOR_CONFIG sets the config path
	Looked        []string // where Visor looked for the config
	Moved         bool     // false: running from the disk image or a quarantine copy
	User          string   // this Mac's user, for the commands Doctor suggests
	Onboarded     bool
	Notify        bool // notifications are on (the Ready toggle starts from it)
	// StartCommand is the command that starts supervisord ("" when it isn't
	// stopped, isn't installed, or has no socket to reach). Foreground: the
	// config keeps supervisord in the foreground, so launchd should run it
	// and Visor doesn't.
	StartCommand string
	Foreground   bool
	// Fixes are what Visor can do about the situation, the best one first.
	// Guide is what stands in the way when it can't.
	Fixes []fix.Plan
	Guide *GuideView
	// Note is what a fix that worked left to know.
	Note string
	// Failure says why the last fix didn't work, or which config mistake
	// stops supervisord from starting.
	Failure *fix.Explanation
	// Left are programs that run on without a supervisord, also when all is
	// well otherwise. LeftKey names this list for StopLeft, and LeftCommand
	// stops those that aren't this user's ("" when all are).
	Left        []LeftView
	LeftKey     string
	LeftCommand string
	// Doubled are the supervisords that run this config when there are two
	// or more ("process 4120, of root").
	Doubled []string
	// Linux is the Linux advice (nil on macOS).
	Linux *LinuxAdvice
}

// DoctorService runs Doctor's checks (internal/doctor) against this Mac,
// saves a config the person points it to, and finishes first-run setup.
// A fix runs only when the person clicks it (Fix).
type DoctorService struct {
	rt       *Runtime
	settings *SettingsService
	login    *LoginItemService // nil: launch at login is left alone

	find      func() (path, version string, err error) // supervisord on the login PATH
	moved     func() bool
	fixes     fixHost          // what the fixes ask this computer
	startWait time.Duration    // how long a started supervisord gets to answer
	host      func() hostFacts // the Linux facts behind LinuxAdvice
	emit      func(name string, data any)
	openURL   func(string) error
	terminal  func(text string) error

	mu      sync.Mutex
	running *fixRun     // the fix that runs now, nil when none does
	opened  *openedConf // the change Put it back would undo
}

// NewDoctorService returns a DoctorService. login may be nil.
func NewDoctorService(rt *Runtime, s *SettingsService, login *LoginItemService) *DoctorService {
	return &DoctorService{
		rt: rt, settings: s, login: login,
		find: testFind(doctor.FindIn(platform.LoginPATH)), moved: platform.Moved,
		fixes:     realFixHost(),
		startWait: 10 * time.Second,
		host:      realHostFacts,
		emit:      WailsEmit,
		openURL:   openInBrowser,
		terminal:  showInTerminal,
	}
}

// pingTimeout keeps Check again quick when nothing answers.
const pingTimeout = 3 * time.Second

// Run runs the checks now. When Visor is used with remote servers only and
// supervisord turns out to answer, this computer is in use from now on.
func (s *DoctorService) Run() DoctorView {
	v := s.look().view
	if answers(v) && s.rt.Settings().RemoteOnly {
		_ = s.rt.Reconnect() // turns RemoteOnly off; the view says what was found either way
	}
	return v
}

func answers(v DoctorView) bool {
	return v.Situation == string(doctor.Ready) || v.Situation == string(doctor.NotWritable)
}

// checked is one run of the checks: what the page shows and what a fix is
// planned from.
type checked struct {
	view   DoctorView
	report doctor.Report
	d      config.Discovery
	bin    string           // supervisord, "" when it wasn't found
	inv    config.Inventory // the included files
	all    config.Inventory // with the programs of supervisord.conf itself
	// Set by look.
	left  []procs.Left
	alive []procs.Supervisord
}

// check runs the checks. It plans nothing and looks at no process.
func (s *DoctorService) check() checked {
	cur := s.rt.Settings()
	env := s.settings.envPath
	var (
		found config.Discovery
		bin   string
	)
	r := doctor.Run(doctor.Probe{
		FindSupervisord: func() (string, string, error) {
			path, version, err := s.find()
			bin = path
			return path, version, err
		},
		Resolve: func() (config.Discovery, []string, error) {
			path := cur.ConfigPath
			if env != "" {
				path = env
			}
			if path != "" {
				d, err := config.Resolve(path)
				found = d
				return d, []string{path}, err
			}
			d, err := config.Discover(config.DefaultPaths)
			found = d
			return d, append([]string(nil), config.DefaultPaths...), err
		},
		Ping: func(d config.Discovery) (int, error) {
			user, pass, err := s.credentials(cur, d)
			if err != nil {
				return 0, fmt.Errorf("%w: %w", doctor.ErrCredentials, err)
			}
			d.Username, d.Password = user, pass
			return doctor.Ping(pingTimeout)(d)
		},
		Writable: platform.DirWritable,
		Asks: func(dir string) bool {
			return s.fixes.canAsk() && s.fixes.rootOnly(dir) == nil && s.fixes.rootOnly(found.ConfigPath) == nil
		},
		Exists: func(dir string) bool {
			fi, err := os.Stat(dir)
			return err == nil && fi.IsDir()
		},
		Inventory: func(d config.Discovery) (int, error) {
			inv, err := config.LoadInventory(d)
			return len(inv.Files), err
		},
		Override:    func() (string, bool) { return env, env != "" },
		BundleMoved: s.moved,
	})
	v := DoctorView{
		Steps: r.Steps, Situation: string(r.Situation), Version: r.Version,
		Processes: r.Processes, Configs: r.Configs, ConfigPath: r.ConfigPath, IncludeDir: r.IncludeDir, IncludeMissing: r.IncludeMissing,
		Overridden: r.Overridden, Looked: r.Looked, Moved: r.Moved,
		Onboarded: cur.Onboarded, Notify: cur.Notify.Enabled,
	}
	if u, err := user.Current(); err == nil {
		v.User = u.Username
	}
	var family platform.Family
	if platform.Current() == platform.Linux && s.host != nil {
		h := s.host()
		family = h.Distro.Family
		v.Linux = linuxAdvice(h, r, found, v.User)
	}
	c := checked{report: r, d: found, bin: bin}
	if found.ConfigPath != "" {
		c.inv, _ = config.LoadInventory(found)
		c.all, _ = config.LoadAll(found)
	}
	if r.Situation == doctor.NotWritable && !r.IncludeMissing {
		v.FolderCommand = folderCommand(c, r.IncludeDir)
	}
	// Only a stopped supervisord that Visor found and could then reach.
	if r.Situation == doctor.Down && bin != "" && found.Transport != nil {
		if cmd, ok := doctor.PlanSystemStart(found, family); ok && v.Linux != nil {
			v.StartCommand = cmd // a system service: systemctl starts it
		} else {
			v.StartCommand, _ = fix.StartCommand(found, bin, s.fixes.brews())
			v.Foreground = found.NoDaemon
		}
	}
	c.view = v
	return c
}

// folderCommand is the command that gives this user the include folder.
func folderCommand(c checked, dir string) string {
	var files []string
	for _, f := range c.inv.Files {
		files = append(files, f.Path)
	}
	home, _ := os.UserHomeDir()
	return doctor.FolderCommand(dir, c.d.ConfigPath, home, files)
}

// credentials are the username and password Visor connects with: the ones
// saved in Settings (password from the Keychain), else the config's. A
// Keychain that refuses is an error, not an empty password.
func (s *DoctorService) credentials(cur settings.Settings, d config.Discovery) (string, string, error) {
	pass := ""
	if cur.Username != "" && s.settings.keychain != nil {
		var err error
		if pass, err = settings.Password(s.settings.keychain, d.ConfigPath); err != nil {
			return "", "", err
		}
	}
	user, pass := settings.Credentials(cur.Username, pass, d.Username, d.Password)
	return user, pass, nil
}

// UseConfig saves path as the config Visor uses and runs the checks again.
// A missing file, a folder, or a file that isn't a supervisord.conf is
// refused and nothing is saved. With VISOR_CONFIG set it refuses, because
// the saved path would be ignored.
func (s *DoctorService) UseConfig(path string) (DoctorView, error) {
	path = strings.TrimSpace(path)
	switch {
	case s.settings.envPath != "":
		return s.Run(), fmt.Errorf("VISOR_CONFIG is set to %s, so Visor uses that file. Unset it to choose another", s.settings.envPath)
	case path == "":
		return s.Run(), errors.New("enter the path to your supervisord.conf, or choose it")
	}
	cur := s.rt.Settings()
	if _, err := s.settings.SaveConnection(ConnectionInput{ConfigPath: path, Username: cur.Username}); err != nil {
		return s.Run(), err
	}
	return s.Run(), nil
}

// FinishRemote finishes first-run setup with remote servers only: this
// computer's supervisord is left alone until it answers.
func (s *DoctorService) FinishRemote() error { return s.settings.FinishRemote() }

// Finish records that first-run setup is done, with the notification
// switch as the person left it, and turns launch at login on when asked.
// Setup counts as done even when launch at login can't turn on; the
// returned warning says so.
func (s *DoctorService) Finish(launchAtLogin, notify bool) (warning string, err error) {
	if _, err := s.settings.FinishSetup(notify); err != nil {
		return "", err
	}
	if launchAtLogin && s.login != nil {
		if _, err := s.login.SetLaunchAtLogin(true); err != nil {
			return fmt.Sprintf("Visor won't open at login yet: %v. You can turn it on later in Settings.", err), nil
		}
	}
	return "", nil
}
