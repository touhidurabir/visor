package fix

import (
	"errors"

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
			Why: needs, Do: "Run the commands below in a terminal, then check again.", Commands: f.Commands}, true
	case errors.Is(f.Err, admin.ErrBrokenOff):
		return Explanation{Title: "It stopped before it was done", What: "The administrator’s part started, and Visor can’t tell how far it got.",
			Why: "The system ended it, or its window went away.", Do: "Check again to see how things are now."}, true
	case errors.Is(f.Err, ErrStillThere):
		return Explanation{Title: "The old supervisord isn’t gone", What: "Something it ran is still there, so Visor started nothing.",
			Why: "Starting yours now would run that twice.", Do: "The details name it. Stop it, then check again."}, true
	case errors.Is(f.Err, ErrConfigRefused):
		e := configMistake(f.Output, f.Facts.Config)
		e.What = "Visor asked supervisord about the change first, and it said no. Nothing was changed."
		return e, true
	}
	var ae AdminError
	if !errors.As(f.Err, &ae) {
		return Explanation{}, false
	}
	switch ae.Code {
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
		return Explanation{Title: "supervisord is still stopping its programs", What: "It was asked to restart and hasn’t come back yet.",
			Why: "A program takes very long to stop.", Do: "Wait a moment, then check again."}, true
	case admin.CodeUnsafe:
		return Explanation{Title: "Visor won’t change this as the administrator", What: "Nothing was changed.",
			Why: "Somebody other than the administrator can write to a folder on the way, so they could swap the file.", Do: "The details name the place."}, true
	case admin.CodeChanged:
		return Explanation{Title: "The file changed meanwhile", What: "Somebody changed it after you looked, so Visor left it alone.", Why: "Saving now would lose that change.", Do: "Look again, then repeat it."}, true
	case admin.CodeGone:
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
