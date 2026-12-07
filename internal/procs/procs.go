// Package procs reads this computer's process list to find what a fix must
// know about: every supervisord and whose it is, and programs that run on
// without one. It asks ps once per check: macOS hides the arguments of
// other users' processes from everything else, and supervisord's own
// process name is only "Python".
package procs

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Proc is one process. Command is its arguments joined by spaces.
type Proc struct {
	PID, PPID, UID int
	Command        string
}

const psTimeout = 10 * time.Second

// List is every process on this computer.
func List(ctx context.Context) ([]Proc, error) {
	ctx, cancel := context.WithTimeout(ctx, psTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/ps", "-axww", "-o", "pid=,ppid=,uid=,command=")
	// An app opened from Finder has no LANG, and ps garbles what isn't ASCII.
	locale := "C.UTF-8"
	if runtime.GOOS == "darwin" {
		locale = "en_US.UTF-8"
	}
	cmd.Env = append(os.Environ(), "LC_ALL="+locale)
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	return Parse(string(out)), nil
}

// Parse reads ps's lines. A line that isn't one is skipped.
func Parse(out string) []Proc {
	var ps []Proc
next:
	for _, line := range strings.Split(out, "\n") {
		var n [3]int
		rest := line
		for i := range n {
			rest = strings.TrimLeft(rest, " ")
			word, after, ok := strings.Cut(rest, " ")
			v, err := strconv.Atoi(word)
			if !ok || err != nil {
				continue next
			}
			n[i], rest = v, after
		}
		ps = append(ps, Proc{PID: n[0], PPID: n[1], UID: n[2], Command: strings.TrimSpace(rest)})
	}
	return ps
}

// StartTime is when the process started, as ps words it: with its number,
// it tells one process from a later one that got the same number.
func StartTime(ctx context.Context, pid int) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, psTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/ps", "-o", "lstart=", "-p", strconv.Itoa(pid))
	cmd.Env = []string{"LC_ALL=C"} // as the administrator's script sees it, whatever TZ is set here
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	s := strings.Join(strings.Fields(string(out)), " ")
	if s == "" {
		return "", errors.New("no such process")
	}
	return s, nil
}

// Supervisord is a running supervisord. Config is its -c value as written,
// "" when it has none.
type Supervisord struct {
	Proc
	Config string
	// Guess: only the file name of its config says that it is ours. That is
	// enough to start no second one, and never enough to stop it.
	Guess bool
	bin   string // the supervisord file it was started from
	args  string // what follows it
}

// Supervisords are the supervisords among ps: the program itself, or Python
// running it. An editor, a shell or grep that only names it isn't one.
func Supervisords(ps []Proc) []Supervisord {
	var out []Supervisord
	for _, p := range ps {
		if !strings.Contains(p.Command, "supervisord") {
			continue // and no file its user named is looked up
		}
		bin, args := program(p.Command)
		if strings.HasPrefix(strings.ToLower(filepath.Base(bin)), "python") {
			for strings.HasPrefix(args, "-") {
				var flag string
				if flag, args = cutWord(args); flag == "-m" {
					if bin, args = cutWord(args); bin == "supervisor.supervisord" {
						bin = "supervisord"
					}
					break
				}
			}
			if bin != "supervisord" {
				bin, args = program(args)
			}
		}
		if filepath.Base(bin) == "supervisord" {
			out = append(out, Supervisord{Proc: p, Config: configArg(args), bin: bin, args: args})
		}
	}
	return out
}

func cutWord(s string) (word, rest string) {
	word, rest, _ = strings.Cut(strings.TrimLeft(s, " "), " ")
	return word, strings.TrimLeft(rest, " ")
}

var isFile = func(path string) bool { // a variable for the tests
	fi, err := os.Stat(path)
	return err == nil && fi.Mode().IsRegular()
}

// program cuts the program off a command line. ps joins the arguments with
// spaces, so a path with a space in it is the shortest one that is a file.
func program(command string) (path, args string) {
	if strings.HasPrefix(command, "/") {
		for i, tries := 0, 0; i < len(command) && tries < 12; tries++ {
			n := strings.IndexByte(command[i:], ' ')
			if n < 0 {
				i = len(command)
			} else {
				i += n
			}
			if isFile(command[:i]) {
				return command[:i], strings.TrimLeft(command[i:], " ")
			}
			i++
		}
	}
	return cutWord(command)
}

// confOption is supervisord's option for its config: alone, behind others
// that take no value (-nc), or in full.
var (
	confOption = regexp.MustCompile(`(?:^| )(?:-[nstkvh]*c|--configuration)(?: +|=|)`)
	nextOption = regexp.MustCompile(` +--?[A-Za-z]`)
)

// configArg is the config path in supervisord's arguments, up to the next
// option.
func configArg(args string) string {
	m := confOption.FindStringIndex(args)
	if m == nil {
		return ""
	}
	v := args[m[1]:]
	if n := nextOption.FindStringIndex(v); n != nil {
		v = v[:n[0]]
	}
	return strings.TrimSpace(v)
}

// names reports whether args give exactly conf as the config, whatever
// characters are in its path.
func names(args, conf string) bool {
	for _, m := range confOption.FindAllStringIndex(args, -1) {
		if rest, ok := strings.CutPrefix(args[m[1]:], conf); ok && (strings.TrimSpace(rest) == "" || nextOption.FindStringIndex(rest) != nil && nextOption.FindStringIndex(rest)[0] == 0) {
			return true
		}
	}
	return false
}

// Using are the supervisords that run the config at conf, whoever owns
// them. cwd says which folder a process works in ("" when that is hidden:
// another user's). Where a relative path can't be followed, because the
// folder is hidden or the process has left it since, a config with the same
// name is a Guess: starting a second supervisord is worse than asking about
// one too many.
func Using(ps []Proc, conf string, cwd func(pid int) string) []Supervisord {
	resolved := real(conf)
	var out []Supervisord
	for _, s := range Supervisords(ps) {
		ours := names(s.args, conf) || names(s.args, resolved)
		if !ours {
			ours, s.Guess = uses(s, resolved, cwd)
		}
		if ours {
			out = append(out, s)
		}
	}
	return out
}

func uses(s Supervisord, conf string, cwd func(pid int) string) (ours, guess bool) {
	paths := []string{s.Config}
	if s.Config == "" {
		// Where supervisord looks by itself, in its order.
		here := filepath.Dir(filepath.Dir(s.bin))
		paths = []string{filepath.Join(here, "etc", "supervisord.conf"), filepath.Join(here, "supervisord.conf"),
			"supervisord.conf", "etc/supervisord.conf", "/etc/supervisord.conf", "/etc/supervisor/supervisord.conf"}
	}
	for _, p := range paths {
		full := p
		if !filepath.IsAbs(p) {
			dir := cwd(s.PID)
			full = filepath.Join(dir, p)
			_, err := os.Stat(full)
			if sameName := filepath.Base(p) == filepath.Base(conf); dir == "" || err != nil && s.Config != "" {
				if sameName {
					return true, true
				}
				continue
			}
		}
		if real(full) == conf {
			return true, false
		}
		if _, err := os.Stat(full); err == nil {
			return false, false // it uses this one, and that isn't ours
		}
	}
	return false, false
}

func real(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return filepath.Clean(p)
}

// Descendants are the processes below pid, at any depth.
func Descendants(ps []Proc, pid int) []Proc {
	below := map[int]bool{pid: true}
	var out []Proc
	for grew := true; grew; {
		grew = false
		for _, p := range ps {
			if below[p.PPID] && !below[p.PID] {
				below[p.PID], grew = true, true
				out = append(out, p)
			}
		}
	}
	return out
}
