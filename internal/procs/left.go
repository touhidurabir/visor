package procs

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/touhidurabir/visor/internal/config"
)

// Program is what one configured process looks like in the process list.
type Program struct {
	Name    string
	Command string // its arguments as ps shows them
	// Script is the same for a script, which its interpreter runs:
	// "/bin/bash /x/run.sh". "" for any other program.
	Script string
	Dir    string // directory=
	Signal syscall.Signal
	Group  bool // stopasgroup=true: the signal goes to its whole group
}

// maxCopies bounds the copies of one program that are looked for.
const maxCopies = 1000

// Programs are the processes inv describes, one per copy.
// shortcut: a command with %(ENV_X)s isn't found, because its value is supervisord's; read it from the process if somebody needs it.
func Programs(inv config.Inventory) []Program {
	var out []Program
	for _, f := range inv.Files {
		for _, p := range f.Programs {
			get := func(k string) string { v, _ := p.Section.Get(k); return strings.TrimSpace(v) }
			start, _ := strconv.Atoi(get("numprocs_start"))
			seen := map[string]bool{}
			for i := start; i < start+min(p.NumProcs, maxCopies); i++ {
				vars := map[string]string{"program_name": p.Name, "group_name": p.Group, "process_num": strconv.Itoa(i),
					"numprocs": strconv.Itoa(p.NumProcs), "here": filepath.Dir(f.Path)}
				words := splitWords(config.Expand(get("command"), vars))
				cmd := strings.Join(words, " ")
				if cmd == "" || seen[cmd] {
					continue
				}
				seen[cmd] = true
				out = append(out, Program{Name: p.Name, Command: cmd, Script: scriptLine(words), Dir: config.Expand(get("directory"), vars),
					Signal: signalOf(get("stopsignal")), Group: isTrue(get("stopasgroup"))})
			}
		}
	}
	return out
}

// scriptLine is how ps shows a script: the interpreter of its first line
// comes first. env runs the one it names.
func scriptLine(words []string) string {
	if !filepath.IsAbs(words[0]) || !isFile(words[0]) { // opening a pipe would wait for its writer
		return ""
	}
	f, err := os.Open(words[0])
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	head := make([]byte, 256)
	n, _ := f.Read(head)
	line, _, _ := strings.Cut(string(head[:n]), "\n")
	line, ok := strings.CutPrefix(line, "#!")
	with := strings.Fields(line)
	if !ok || len(with) == 0 {
		return ""
	}
	if filepath.Base(with[0]) == "env" && len(with) > 1 {
		with = with[1:]
	}
	return strings.Join(append(with, words...), " ")
}

func isTrue(v string) bool {
	switch strings.ToLower(v) {
	case "true", "yes", "on", "1":
		return true
	}
	return false
}

func signalOf(v string) syscall.Signal {
	v = strings.ToUpper(v)
	var s syscall.Signal
	if n, err := strconv.Atoi(v); err == nil && n > 0 {
		s = syscall.Signal(n)
	} else {
		s = unix.SignalNum("SIG" + strings.TrimPrefix(v, "SIG"))
	}
	if s == 0 || s == syscall.SIGKILL {
		return syscall.SIGTERM // Visor ends nothing by force
	}
	return s
}

// splitWords splits a command the way supervisord does (POSIX shlex), or
// returns nil when its quotes don't close.
func splitWords(s string) []string {
	var (
		out    []string
		word   strings.Builder
		in     bool
		quote  rune
		escape bool
	)
	for _, c := range s {
		switch {
		case escape:
			if quote == '"' && c != '"' && c != '\\' {
				word.WriteRune('\\')
			}
			word.WriteRune(c)
			escape = false
		case c == '\\' && quote != '\'':
			escape, in = true, true
		case quote != 0:
			if c == quote {
				quote = 0
			} else {
				word.WriteRune(c)
			}
		case c == '\'' || c == '"':
			quote, in = c, true
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			if in {
				out = append(out, word.String())
				word.Reset()
				in = false
			}
		default:
			word.WriteRune(c)
			in = true
		}
	}
	if quote != 0 || escape {
		return nil
	}
	if in {
		out = append(out, word.String())
	}
	return out
}

// Left is a program that runs on without a supervisord.
type Left struct {
	Proc
	Program string
	Signal  syscall.Signal
	Group   bool
	Mine    bool // this user's, so this user can stop it
}

// LeftRunning are the processes that have exactly the command of a
// configured program but no parent any more, as a killed supervisord
// leaves them. One that somebody started in a terminal has a parent. A
// command that names no file by its full path counts only in the program's
// own folder, because another project may run the same one. Another user's
// counts all the same: its folder is hidden, so it could be ours.
func LeftRunning(ps []Proc, programs []Program, cwd func(pid int) string) []Left {
	adopters := map[int]bool{1: true} // systemd --user adopts them on Linux
	for _, p := range ps {
		if w, rest := cutWord(p.Command); filepath.Base(w) == "systemd" && strings.HasPrefix(rest, "--user") {
			adopters[p.PID] = true
		}
	}
	var out []Left
	for _, p := range ps {
		if !adopters[p.PPID] {
			continue
		}
		for _, prog := range programs {
			if !isCommand(p.Command, prog.Command) && !isCommand(p.Command, prog.Script) || !inItsFolder(p, prog, cwd) {
				continue
			}
			out = append(out, Left{Proc: p, Program: prog.Name, Signal: prog.Signal, Group: prog.Group, Mine: p.UID == os.Getuid()})
			break
		}
	}
	return out
}

// sharedBins hold programs any project runs, and runners are programs that
// run a project's own file: neither path says whose process it is.
var (
	sharedBins = []string{"/bin", "/usr/bin", "/usr/local/bin", "/opt/homebrew/bin", "/usr/sbin", "/sbin", "/snap/bin"}
	runners    = []string{"php", "node", "npm", "npx", "pnpm", "yarn", "bun", "deno", "python", "ruby", "bundle", "perl", "java", "composer"}
)

func inItsFolder(p Proc, prog Program, cwd func(pid int) string) bool {
	first, args := cutWord(prog.Command)
	if strings.Contains(" "+args, " /") {
		return true
	}
	if prog.Dir != "" {
		dir := cwd(p.PID)
		if dir == "" {
			return p.UID != os.Getuid()
		}
		return real(dir) == real(prog.Dir)
	}
	if !filepath.IsAbs(first) {
		return false
	}
	runs := slices.ContainsFunc(runners, func(r string) bool { return strings.HasPrefix(filepath.Base(first), r) })
	return args == "" || !runs && (prog.Script != "" || !slices.Contains(sharedBins, filepath.Dir(first)))
}

// macPython is how Homebrew's and python.org's Python show up in ps,
// whatever it was started as.
const macPython = "/Python.app/Contents/MacOS/Python"

// isCommand reports whether a process shown as command was started as want.
func isCommand(command, want string) bool {
	if want == "" || command == want {
		return want != ""
	}
	i := strings.Index(command, macPython+" ")
	first, args := cutWord(want)
	return i > 0 && strings.HasPrefix(filepath.Base(first), "python") && command[i+len(macPython)+1:] == args
}

// Stop sends each of left its stop signal and waits until they have ended,
// for wait at most. It returns those that haven't. Nothing is ever killed
// with SIGKILL, and a number that belongs to another program by now gets
// no signal.
func Stop(ctx context.Context, left []Left, wait time.Duration) ([]Left, error) {
	running, err := still(ctx, left)
	if err != nil {
		return left, err
	}
	for _, l := range running {
		if l.UID != os.Getuid() {
			continue
		}
		pid := l.PID
		if pg, err := syscall.Getpgid(pid); l.Group && err == nil && pg == pid {
			pid = -pid
		}
		_ = syscall.Kill(pid, l.Signal)
	}
	for deadline := time.Now().Add(wait); ; {
		if running, err = still(ctx, left); err != nil || len(running) == 0 || !time.Now().Before(deadline) {
			return running, err
		}
		select {
		case <-ctx.Done():
			return running, ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// still are those of left that run now, as the same program.
func still(ctx context.Context, left []Left) ([]Left, error) {
	ps, err := List(ctx)
	if err != nil {
		return nil, err
	}
	now := map[int]string{}
	for _, p := range ps {
		now[p.PID] = p.Command
	}
	var out []Left
	for _, l := range left {
		if c, ok := now[l.PID]; ok && c == l.Command {
			out = append(out, l)
		}
	}
	return out, nil
}
