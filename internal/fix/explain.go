// Package fix does what Doctor used to only describe: it plans a fix from
// what the checks found, runs its steps as this user (or, through
// internal/admin, as the administrator after the system has asked), and
// says in plain words why one failed.
package fix

import (
	"errors"
	"fmt"
	"os/user"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/touhidurabir/visor/internal/admin"
	"github.com/touhidurabir/visor/internal/procs"
	"github.com/touhidurabir/visor/internal/validate"
)

// ID names a fix.
type ID string

// The fixes that need no administrator.
const (
	Setup  ID = "setup"  // install supervisord and start it
	Start  ID = "start"  // start a stopped one
	Folder ID = "folder" // create the folder programs go in
	// OwnFolder makes a config folder that isn't this user's theirs, inside
	// a folder that is.
	OwnFolder ID = "own-folder"
	UndoConf  ID = "undo-conf" // put supervisord.conf back as it was
)

// The fixes that ask for the administrator.
const (
	Takeover   ID = "takeover"    // run root's supervisord as this user
	OpenSocket ID = "open-socket" // let this user in, keep it as root's
)

// Action is the one button an explanation can have.
type Action string

const (
	Retry      Action = "retry"
	OpenConfig Action = "open-config" // Arg is the file, opened in Visor's editor
	Terminal   Action = "terminal"    // open a terminal that shows Commands
)

// Explanation says why a fix failed. Details is the full output.
type Explanation struct {
	Title, What, Why, Do string
	Action               Action
	Arg, Details         string
	// Commands do the same by hand, where Visor couldn't ask for the
	// administrator.
	Commands string
}

// Failure is what is known about a fix that failed.
type Failure struct {
	Fix    ID
	Step   string // the title of the step that failed, "" when all ran
	Err    error  // nil: every command worked, but the checks still fail
	Output string
	// ConfigCheck is what supervisord's parser says is wrong ("" for nothing).
	ConfigCheck string
	Log         string // supervisord's log since the fix began
	Journal     string // the system service's journal (Linux)
	// Undone: an earlier step's change was taken back. NotUndone: it
	// couldn't be.
	Undone    bool
	NotUndone error
	Commands  string // the plan's commands, for doing it by hand
	Facts     Facts
}

// Facts are what Visor could see itself after the failure.
type Facts struct {
	Config    string              // supervisord.conf
	Others    []procs.Supervisord // other supervisords on this config
	DiskFree  uint64              // bytes; 0 when unknown
	BrewOwner string
}

// Explain words a failure. Output is matched only to choose the words:
// whether a fix worked always comes from the checks.
func Explain(f Failure) Explanation {
	e := explain(f)
	if e.What == "" {
		switch {
		case errors.Is(f.Err, ErrAlive):
			e.What = "Visor started nothing."
		case f.Fix == Start || f.Err == nil:
			e.What = "Visor started supervisord, and it stopped straight away."
		case f.Step != "":
			e.What = "Visor stopped at “" + f.Step + "”."
		default:
			e.What = "Visor couldn’t finish."
		}
	}
	if e.Action == "" {
		e.Action = Retry
	}
	switch {
	case f.NotUndone != nil:
		e.What += " The old supervisord.conf couldn’t be put back: its copy is in Visor’s backups."
	case f.Undone && f.Fix == OpenSocket && !errors.Is(f.Err, admin.ErrDismissed) && !errors.Is(f.Err, admin.ErrNotAllowed) && !errors.Is(f.Err, admin.ErrNoWindow):
		e.What += " Visor put the old supervisord.conf back."
	}
	var parts []string
	for _, p := range []string{f.Output, f.ConfigCheck, f.Log, f.Journal} {
		if p = strings.TrimSpace(p); p != "" {
			parts = append(parts, p)
		}
	}
	if f.Err != nil {
		parts = append(parts, f.Err.Error())
	}
	if len(parts) == 0 {
		parts = []string{"There was no output."}
	}
	e.Details = strings.Join(parts, "\n")
	for _, s := range []*string{&e.What, &e.Why, &e.Do, &e.Details} {
		*s = hideSecrets(*s)
	}
	return e
}

// known are the texts Visor recognises in a command's output, supervisord's
// log or the journal, in order.
var known = []struct {
	match *regexp.Regexp
	say   func(f Failure, m []string) Explanation
}{
	{regexp.MustCompile(`No space left on device`), func(f Failure, _ []string) Explanation {
		why := "There is no room left to write to."
		if f.Facts.DiskFree > 0 {
			why = fmt.Sprintf("Only %d MB are free.", f.Facts.DiskFree>>20)
		}
		return Explanation{Title: "The disk is full", Why: why, Do: "Make some room, then try again."}
	}},
	{regexp.MustCompile(`process has already locked|Operation already in progress`), func(Failure, []string) Explanation {
		return Explanation{Title: "Homebrew is busy", What: "Homebrew didn’t start.",
			Why: "Another brew command is running, and only one can work at a time.", Do: "Wait for it to finish, then try again."}
	}},
	{regexp.MustCompile(`not writable by your user`), func(f Failure, _ []string) Explanation {
		owner := f.Facts.BrewOwner
		if owner == "" {
			owner = "another user"
		}
		return Explanation{Title: "Homebrew isn’t yours to use", What: "Homebrew can’t write to its own folders.", Why: "Its folders belong to " + owner + ".",
			Do: "Ask " + owner + " to install supervisor, or follow Homebrew’s own advice in the details."}
	}},
	{regexp.MustCompile(`Could not resolve host|Failed to download resource|Failed to connect|curl: \(\d+\)`), func(Failure, []string) Explanation {
		return Explanation{Title: "Homebrew couldn’t download it", What: "Homebrew stopped while downloading supervisor.",
			Why: "This Mac couldn’t reach Homebrew’s download server.", Do: "Check your internet connection or VPN, then try again."}
	}},
	{regexp.MustCompile(`Not permitted to chown`), func(Failure, []string) Explanation {
		return Explanation{Title: fixConfig, Why: "supervisord.conf gives the socket to another user (chown=), which only the administrator can do.",
			Do: "Remove the chown= line under [unix_http_server]."}
	}},
	{regexp.MustCompile(`[Aa]nother program is already listening|Address already in use`), func(f Failure, _ []string) Explanation {
		if e, ok := otherRuns(f); ok {
			return e
		}
		return Explanation{Title: "Something else uses its socket or port", Why: "Another program, usually a second supervisord, is listening there already.",
			Do: "Stop that one first, then check again."}
	}},
	{regexp.MustCompile(`Permission denied: '([^']+)'`), func(_ Failure, m []string) Explanation {
		return Explanation{Title: "supervisord can’t write its files", Why: m[1] + " belongs to somebody else. That happens when it was started with sudo before.",
			Do: "Start again, and Visor moves it aside first."}
	}},
}

const fixConfig = "Fix the config, then start again"

func explain(f Failure) Explanation {
	if e, ok := adminReason(f); ok {
		return e
	}
	if f.ConfigCheck != "" {
		return configMistake(f.ConfigCheck, f.Facts.Config)
	}
	text := strings.Join([]string{f.Output, f.Log, f.Journal}, "\n")
	for _, k := range known {
		if m := k.match.FindStringSubmatch(text); m != nil {
			return k.say(f, m)
		}
	}
	// supervisord names the config it can't use in its journal or output too.
	if inSection.MatchString(text) || noHeader.MatchString(text) {
		return configMistake(text, f.Facts.Config)
	}
	if e, ok := otherRuns(f); ok {
		return e
	}
	if errors.Is(f.Err, ErrAlive) {
		return Explanation{Title: "supervisord came back by itself", Why: "One with this config was running by the time Visor wanted to start it.", Do: "Check again."}
	}
	e := Explanation{Title: "That didn’t work", Why: "Visor doesn’t know this one.",
		Do: "The full output is in the details. Copy it to look it up or to ask for help."}
	if f.Err == nil {
		e.What = "Every step ran, but supervisord doesn’t answer."
	}
	return e
}

func otherRuns(f Failure) (Explanation, bool) {
	if len(f.Facts.Others) == 0 {
		return Explanation{}, false
	}
	o := f.Facts.Others[0]
	return Explanation{Title: "Another supervisord is already running",
		Why: "It belongs to " + UserName(o.UID) + " and has process number " + strconv.Itoa(o.PID) + ".",
		Do:  "Use that one, or stop it first. Two would run every program twice."}, true
}

// UserName is the name of a user number, or the number itself.
func UserName(uid int) string {
	if uid == 0 {
		return "root"
	}
	if u, err := user.LookupId(strconv.Itoa(uid)); err == nil {
		return u.Username
	}
	return "user " + strconv.Itoa(uid)
}

var (
	inSection = regexp.MustCompile(`Error: ([^\n]*?) in section '([^'\n]+)' \(file: '([^'\n]+)'\)`)
	noHeader  = regexp.MustCompile(`no section headers\.\s*file: '([^'\n]+)', line: (\d+)`)
	logDir    = regexp.MustCompile(`directory named as part of the path (\S.*) does not exist`)
	badName   = regexp.MustCompile(`Invalid user name (\S+)`)
)

// configMistake words what supervisord's parser says about a file.
func configMistake(out, conf string) Explanation {
	e := Explanation{Title: fixConfig, Why: "supervisord can’t use its config.", Do: "supervisord’s own words are in the details."}
	// open offers the file in Visor's editor. supervisord.conf itself isn't
	// edited there.
	open := func(path, do string) {
		if path == conf {
			e.Do = do + conf + ", with a text editor."
			return
		}
		e.Do, e.Action, e.Arg = do+filepath.Base(path)+".", OpenConfig, path
	}
	if m := noHeader.FindStringSubmatch(out); m != nil {
		e.Why = "supervisord can’t read line " + m[2] + " of " + filepath.Base(m[1]) + ". Every program starts with a line like [program:name]."
		open(m[1], "Fix that line in ")
		if e.Action == OpenConfig {
			e.Do = "Fix that line."
		}
		return e
	}
	m := inSection.FindStringSubmatch(out)
	if m == nil {
		return e
	}
	msg, section, path := m[1], m[2], m[3]
	who, short := "supervisord", "supervisord"
	if kind, name, ok := strings.Cut(section, ":"); ok {
		who, short = "The "+kind+" “"+name+"”", "“"+name+"”"
	}
	switch {
	case strings.Contains(msg, "does not specify a command"):
		e.Why = who + " has no command, so supervisord doesn’t know what to run."
		open(path, "Add a command line to ")
	case logDir.MatchString(msg):
		e.Why = who + " writes its log to " + filepath.Dir(logDir.FindStringSubmatch(msg)[1]) + ", and that folder doesn’t exist."
		open(path, "Create the folder, or change the path in ")
	case badName.MatchString(msg):
		e.Why = who + " runs as the user “" + badName.FindStringSubmatch(msg)[1] + "”, and there is no such user."
		open(path, "Change or remove the user line in ")
	case strings.Contains(msg, "%(process_num) must be present"):
		e.Why = who + " runs several copies, and they all have the same name."
		open(path, "Add process_name=%(program_name)s_%(process_num)02d to ")
	default:
		e.Why = "supervisord can’t use a setting of " + short + ": " + msg
		open(path, "Correct it in ")
	}
	return e
}

var (
	passwordLine = regexp.MustCompile(`(?i)(password[ \t]*[=:][ \t]*)[^\n]+`)
	envFormat    = regexp.MustCompile(`(?s)Format string '.*?' for '([^'\n]+)\.environment'`)
	envPairs     = regexp.MustCompile(`(?s)(key/value pairs in value )'.*?'( in section|\n|$)`)
)

// hideSecrets takes passwords and environment values out of text a person
// may copy into a bug report.
func hideSecrets(s string) string {
	s = envFormat.ReplaceAllString(s, "Format string '"+validate.Hidden+"' for '$1.environment'")
	s = envPairs.ReplaceAllString(s, "${1}'"+validate.Hidden+"'$2")
	s = passwordLine.ReplaceAllString(s, "${1}"+validate.Hidden)
	return validate.HideEnv(s)
}
