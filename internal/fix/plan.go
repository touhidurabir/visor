package fix

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/touhidurabir/visor/internal/procs"
)

// Step is one line of a fix, as the person reads it.
type Step struct {
	Title, Detail string
	Admin         bool // runs as the administrator
}

// Plan is a fix that is ready to run: what it does in words, the commands
// a person could type instead, and the actions themselves. The page only
// gets the words and the Key.
type Plan struct {
	ID                  ID
	Title, Button, Meta string
	Badge               string
	Steps               []Step
	Warnings            []string
	Left                []procs.Left `json:"-"` // programs left running that a start would double
	Commands            string
	// File, Before and After are the config a plan changes, for the page's
	// diff ("" when it changes none).
	File, Before, After string
	Key                 string // a hash of everything the plan does

	do []action // one per step; the last one may do several
}

// Guide names what stands in the way when there is no plan: the page says
// what to do about it.
type Guide string

const (
	GuideHomebrew      Guide = "homebrew"       // Homebrew isn't installed (Apple Silicon)
	GuideHomebrewIntel Guide = "homebrew-intel" // … on an Intel Mac, where its installer doesn't work
	GuideHomebrewOwner Guide = "homebrew-owner" // its folders belong to another user
	GuideDevTools      Guide = "devtools"       // an Intel Mac without Apple's developer tools
	GuideAliveOther    Guide = "alive-other"    // another user's supervisord runs this config
	GuideLeftOther     Guide = "left-other"     // another user's programs are left running
	GuideRoot          Guide = "root"           // root's supervisord, where no fix is safe
	GuideUnchecked     Guide = "unchecked"      // what runs can't be stopped safely: its config couldn't be checked
	GuideConfig        Guide = "config"         // supervisord's parser refuses the config
)

func (p *Plan) add(s Step, a action) {
	p.Steps, p.do = append(p.Steps, s), append(p.do, a)
}

// more adds a step that the last action does too.
func (p *Plan) more(s Step) { p.Steps = append(p.Steps, s) }

// seal makes the key, after the last step was added.
func (p Plan) seal() Plan {
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%s\n%s\n%+v\n%q\n%q\n", p.ID, p.Commands, p.Steps, p.Warnings, []string{p.File, p.Before, p.After})
	for _, a := range p.do {
		_, _ = fmt.Fprintf(h, "%T %+v\n", a, a)
	}
	for _, l := range p.Left {
		_, _ = fmt.Fprintf(h, "%d %s\n", l.PID, l.Command)
	}
	p.Key = hex.EncodeToString(h.Sum(nil))
	return p
}

// shellQuote quotes s for a shell when it needs it, so a shown command can
// be pasted into a terminal.
func shellQuote(s string) string {
	for _, r := range s {
		if !strings.ContainsRune("/.-_@:+,=", r) && (r < '0' || r > '9') && (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') {
			return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
		}
	}
	if s == "" {
		return "''"
	}
	return s
}
