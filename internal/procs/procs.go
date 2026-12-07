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
	out, err := exec.CommandContext(ctx, "/bin/ps", "-axww", "-o", "pid=,ppid=,uid=,command=").Output()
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
	bin    string // the supervisord file it was started from
}

// Supervisords are the supervisords among ps: the program itself, or Python
// running it. An editor, a shell or grep that only names it isn't one.
func Supervisords(ps []Proc) []Supervisord {
	var out []Supervisord
	for _, p := range ps {
		word, rest := cutWord(p.Command)
		if strings.HasPrefix(strings.ToLower(filepath.Base(word)), "python") {
			word, rest = cutWord(rest)
			for strings.HasPrefix(word, "-") {
				word, rest = cutWord(rest)
			}
		}
		if filepath.Base(word) == "supervisord" {
			out = append(out, Supervisord{Proc: p, Config: configArg(rest), bin: word})
		}
	}
	return out
}

func cutWord(s string) (word, rest string) {
	word, rest, _ = strings.Cut(strings.TrimLeft(s, " "), " ")
	return word, strings.TrimLeft(rest, " ")
}

// configArg is the config path in supervisord's arguments. ps joins them
// with spaces, so a path with a space runs up to the next option.
func configArg(args string) string {
	s := " " + args
	for _, opt := range []string{" --configuration=", " --configuration ", " -c"} {
		_, v, ok := strings.Cut(s, opt)
		if !ok {
			continue
		}
		v = strings.TrimLeft(v, " ")
		if i := strings.Index(v, " -"); i >= 0 {
			v = v[:i]
		}
		return strings.TrimSpace(v)
	}
	return ""
}

// Using are the supervisords that run the config at conf, whoever owns
// them. cwd says which folder a process works in ("" when that is hidden:
// another user's). When a relative path can't be followed for that reason,
// a config with the same name counts: starting a second supervisord is
// worse than asking about one too many.
func Using(ps []Proc, conf string, cwd func(pid int) string) []Supervisord {
	conf = real(conf)
	var out []Supervisord
	for _, s := range Supervisords(ps) {
		paths := []string{s.Config}
		if s.Config == "" {
			// Where supervisord looks by itself, in its order.
			here := filepath.Dir(filepath.Dir(s.bin))
			paths = []string{filepath.Join(here, "etc", "supervisord.conf"), filepath.Join(here, "supervisord.conf"),
				"supervisord.conf", "etc/supervisord.conf", "/etc/supervisord.conf", "/etc/supervisor/supervisord.conf"}
		}
		for _, p := range paths {
			if !filepath.IsAbs(p) {
				dir := cwd(s.PID)
				if dir == "" {
					if filepath.Base(p) == filepath.Base(conf) {
						out = append(out, s)
						break
					}
					continue
				}
				p = filepath.Join(dir, p)
			}
			if real(p) == conf {
				out = append(out, s)
				break
			}
			if _, err := os.Stat(p); err == nil {
				break // it uses this one, and that isn't ours
			}
		}
	}
	return out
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
