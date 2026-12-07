package fix

import (
	"errors"
	"regexp"
	"strings"

	"github.com/touhidurabir/visor/internal/admin"
	"github.com/touhidurabir/visor/internal/platform"
)

func thisComputer() string {
	if platform.Current() == platform.Darwin {
		return "this Mac"
	}
	return "this computer"
}

// adminReason words what went wrong with the administrator: the window, or
// the code the script ended with.
func adminReason(f Failure) (Explanation, bool) {
	needs := "This needs an administrator of " + thisComputer() + "."
	ask := "Try again. If you aren’t an administrator, ask one to type their name and password."
	switch {
	case errors.Is(f.Err, admin.ErrDismissed):
		return Explanation{Title: "Nothing was changed", What: "The password window was closed, so Visor didn’t do anything.", Why: needs, Do: ask, Commands: f.Commands}, true
	case errors.Is(f.Err, admin.ErrNotAllowed):
		return Explanation{Title: "Nothing was changed", What: "The password wasn’t accepted, so Visor didn’t do anything.", Why: needs, Do: ask, Commands: f.Commands}, true
	case errors.Is(f.Err, admin.ErrNoWindow):
		return Explanation{Title: "There is no password window here", What: "Your desktop has no password window that Visor can ask with, so nothing was changed.",
			Why: needs, Do: "Run the commands in a terminal, then check again.", Action: Terminal, Commands: f.Commands}, true
	case errors.Is(f.Err, admin.ErrBrokenOff):
		return Explanation{Title: "It stopped before it was done", What: "The administrator’s part started, and Visor can’t tell how far it got.",
			Why: "The system ended it, or its window went away.", Do: "Check again to see how things are now."}, true
	case errors.Is(f.Err, ErrStillThere):
		return Explanation{Title: "The old supervisord isn’t gone", What: "Something it ran is still there, so Visor started nothing.",
			Why: "Starting yours now would run that twice.", Do: "The details name it. Stop it, then check again."}, true
	case errors.Is(f.Err, ErrConfigRefused):
		e := configMistake(f.Output, f.Facts.Config)
		e.What = "Visor asked supervisord about the change first, and it didn’t say yes. Nothing was changed."
		return e, true
	}
	var ae AdminError
	if !errors.As(f.Err, &ae) {
		return Explanation{}, false
	}
	if installed(f.Err) || ae.Code == admin.CodeUndone {
		return notStarted(f, ae), true
	}
	switch ae.Code {
	case admin.CodeInstall:
		return installFailed(f), true
	case admin.CodeExists:
		return Explanation{Title: "There is a file already", What: "Nothing was changed.", Why: "A file with that name is in the folder.", Do: "Choose another name."}, true
	case admin.CodeWrite:
		return Explanation{Title: "The file couldn’t be written", What: "The administrator’s part stopped while writing.", Why: "The details say why, for example a full disk.", Do: "Check that, then try again."}, true
	case admin.CodeOther:
		return Explanation{Title: "supervisord isn’t the same any more", What: "The supervisord you were shown has ended or was started again, so Visor changed nothing.",
			Why: "Something else stopped or restarted it meanwhile.", Do: "Check again."}, true
	case admin.CodeSocket:
		return Explanation{Title: "That socket isn’t supervisord’s", What: "Visor changed nothing as the administrator.",
			Why: "What is at the socket’s path doesn’t belong to the supervisord that runs, or doesn’t answer.", Do: "Check again, and see in the details what it said."}, true
	case admin.CodeLeft:
		return Explanation{Title: "A program didn’t stop", What: "supervisord was asked to stop its programs, and at least one still runs. The others are stopped.",
			Why: "Visor left the administrator’s supervisord running: without it, that program would go on alone.", Do: "The details name it. Try again, or stop it first."}, true
	case admin.CodeSlow:
		return Explanation{Title: "supervisord is still stopping its programs", What: "It was asked to restart and hasn’t come back yet. The change stays in place.",
			Why: "A program takes very long to stop.", Do: "Wait a moment, then check again."}, true
	case admin.CodeRefused:
		return Explanation{Title: "supervisord didn’t take the restart", What: "Visor put the old supervisord.conf back. supervisord runs on as before, and nothing was stopped.",
			Why: "supervisorctl couldn’t reach it: the details say why, for example a wrong serverurl= in [supervisorctl].", Do: "Correct that, then try again."}, true
	case admin.CodeUnsafe:
		return Explanation{Title: "Visor won’t change this as the administrator", What: "Nothing was changed.",
			Why: "Somebody other than the administrator can write to a folder on the way, so they could swap the file.", Do: "The details name the place."}, true
	case admin.CodeChanged:
		return Explanation{Title: "The file changed meanwhile", What: "Somebody changed it after you looked, so Visor left it alone.", Why: "Saving now would lose that change.", Do: "Look again, then repeat it."}, true
	case admin.CodeGone:
		if ae.Op == "start-unit" {
			return Explanation{}, false // the config check and the journal know why
		}
		if f.Fix == Takeover {
			return Explanation{Title: "The old supervisord didn’t end", What: "Its programs are stopped, but it is still running itself, so Visor started nothing.",
				Why: "It didn’t end within 30 seconds.", Do: "Try again."}, true
		}
		e := Explanation{Title: "supervisord didn’t come back with the change", What: "It was restarted and didn’t answer any more.", Why: "The details may say why.", Do: "Check again in a moment: the system starts it again with the old file."}
		if f.ConfigCheck != "" {
			c := configMistake(f.ConfigCheck, f.Facts.Config)
			e.Why, e.Do, e.Action, e.Arg = c.Why, c.Do, c.Action, c.Arg
		}
		return e, true
	}
	return Explanation{}, false
}

// notStarted is the administrator's part that did its work, with a
// supervisord that doesn't run as it should afterwards.
func notStarted(f Failure, ae AdminError) Explanation {
	e := Explanation{Title: "supervisord didn’t start", What: "supervisord is installed, but it didn’t start.", Why: "The details have what it said.", Do: "Check again, or look the message up."}
	if ae.Op != "setup" {
		e.What = "supervisord didn’t start with the change, so Visor put the old supervisord.conf back. It runs as before."
		e.Title = "supervisord didn’t take the change"
	} else if ae.Code == admin.CodeUndone {
		e.Title, e.What = "Visor isn’t let in yet", "supervisord is installed and runs, but it didn’t start with the line that lets Visor in, so Visor took that out again."
	}
	for _, text := range []string{f.ConfigCheck, f.Journal, f.Output} {
		if inSection.MatchString(text) || noHeader.MatchString(text) {
			c := configMistake(text, f.Facts.Config)
			e.Why, e.Do, e.Action, e.Arg = c.Why, c.Do, c.Action, c.Arg
			break
		}
	}
	return e
}

var (
	lockHolder = regexp.MustCompile(`Could not get lock \S+?\.? It is held by process (\d+) \(([^)]*)\)`)
	noPackage  = regexp.MustCompile(`Unable to locate package|has no installation candidate`)
	aptNetwork = regexp.MustCompile(`Could not resolve|Failed to fetch|Temporary failure resolving|Could not connect|Network is unreachable`)
)

// installFailed words what the package tool said.
func installFailed(f Failure) Explanation {
	what := "The install didn’t finish. Nothing else was changed."
	switch {
	case strings.Contains(f.Output, "Could not get lock"):
		why := "Only one program can install at a time, and another one is busy."
		if m := lockHolder.FindStringSubmatch(f.Output); m != nil {
			name := m[2]
			if strings.HasPrefix(name, "unattended-upgr") {
				name = "the system’s own updater"
			}
			why = "Only one program can install at a time, and " + name + " is busy."
		}
		return Explanation{Title: "Another program is installing software", What: "The install didn’t start. Nothing was changed.", Why: why, Do: "Wait for it to finish, then try again."}
	case strings.Contains(f.Output, "No space left on device"):
		return Explanation{Title: "The disk is full", What: what, Why: "There is no room left to write to.", Do: "Make some room, then try again."}
	case aptNetwork.MatchString(f.Output):
		return Explanation{Title: "The package couldn’t be downloaded", What: what, Why: "This computer couldn’t reach its software server.", Do: "Check your internet connection or VPN, then try again."}
	case noPackage.MatchString(f.Output):
		return Explanation{Title: "The package isn’t there", What: what, Why: "Your system’s software list has no supervisor package. On Ubuntu it is in “universe”, which is turned off here.",
			Do: "Turn universe on with the command below, then try again.", Commands: "sudo add-apt-repository universe"}
	}
	return Explanation{Title: "The install didn’t work", What: what, Why: "Visor doesn’t know this one.", Do: "The full output is in the details. Copy it to look it up or to ask for help."}
}
