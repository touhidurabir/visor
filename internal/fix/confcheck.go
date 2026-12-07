package fix

import (
	"bufio"
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// checkScript reads a config the way supervisord does at its start and
// stops there: no program runs and no file is made.
// It works in the folder supervisord would, because a path in a config can
// be relative to that. Python looked for its modules before.
const checkScript = `import os, sys
from supervisor.options import ServerOptions
sys.path[:] = [p for p in sys.path if p]
os.chdir(sys.argv[2])
ServerOptions().realize(["-c", sys.argv[1]])`

const checkTimeout = 10 * time.Second

// otherEnv is supervisord refusing a %(ENV_X)s. Its environment isn't
// Visor's, so that says nothing about the config.
var otherEnv = regexp.MustCompile(`contains names \([^)]*ENV_[^)]*\) which cannot be expanded`)

// CheckConfig asks supervisord's own parser about the config at conf, with
// the Python the supervisord file names in its first line. work is the
// folder supervisord would run in, and env its environment (Visor's own when
// there is none). out is what it says is wrong. ran is
// false when it couldn't be asked: that is no verdict, and nothing that runs
// may be stopped on the strength of it.
func CheckConfig(ctx context.Context, supervisord, conf, work string, env ...string) (out string, ok, ran bool) {
	python := pythonOf(supervisord)
	if python == nil {
		return "", false, false
	}
	dir, err := os.MkdirTemp("", "visor-check-") // Python looks for modules in its folder first
	if err != nil {
		return "", false, false
	}
	defer func() { _ = os.RemoveAll(dir) }()
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, python[0], append(python[1:], "-c", checkScript, conf, work)...)
	cmd.Dir, cmd.Env = dir, env
	cmd.WaitDelay = time.Second
	b, err := cmd.CombinedOutput()
	out = strings.TrimSpace(string(b))
	switch {
	case err == nil:
		return out, true, true
	case ctx.Err() != nil || !strings.Contains("\n"+out, "\nError: ") || otherEnv.MatchString(out) || hiddenFolder(out, work):
		return out, false, false // it didn't get as far as judging the config
	}
	return out, false, true
}

// hiddenFolder reports a refusal over a log folder that this user can't
// look at. supervisord may, when it runs as somebody else.
func hiddenFolder(out, work string) bool {
	m := logDir.FindStringSubmatch(out)
	if m == nil {
		return false
	}
	dir := filepath.Dir(m[1])
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(work, dir)
	}
	_, err := os.Stat(dir)
	return errors.Is(err, fs.ErrPermission)
}

// WhyUnchecked says, inside a sentence, why CheckConfig gave no verdict.
func WhyUnchecked(out string) string {
	switch {
	case otherEnv.MatchString(out):
		return "a config uses a value from supervisord’s own environment, %(ENV_…)s, which Visor can’t see"
	case logDir.MatchString(out):
		return "a config writes its log to a folder you can’t look into"
	}
	return "Visor can’t run supervisord’s own config check here"
}

// pythonOf is the Python that runs the supervisord file, from its first
// line, or nil.
func pythonOf(supervisord string) []string {
	f, err := os.Open(filepath.Clean(supervisord))
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	line, _ := bufio.NewReaderSize(f, 1024).ReadSlice('\n')
	words := strings.Fields(strings.TrimPrefix(string(line), "#!"))
	if !strings.HasPrefix(string(line), "#!") || len(words) == 0 {
		return nil
	}
	name := words[0]
	if filepath.Base(name) == "env" && len(words) > 1 {
		name = words[1]
	} else if _, err := os.Stat(name); err != nil {
		return nil
	}
	if !strings.HasPrefix(strings.ToLower(filepath.Base(name)), "python") {
		return nil
	}
	return words
}

// ServiceEnv is all of the environment Visor can count on where systemd, or
// launchd as root, runs supervisord. A %(ENV_X)s with another name is then
// no verdict instead of a wrong one.
func ServiceEnv() []string { return []string{"PATH=" + os.Getenv("PATH")} }

// LoginEnv is the same for a launchd job of the person's own.
func LoginEnv() []string {
	env := ServiceEnv()
	for _, k := range []string{"HOME", "USER", "LOGNAME", "SHELL", "TMPDIR"} {
		if v, ok := os.LookupEnv(k); ok {
			env = append(env, k+"="+v)
		}
	}
	return env
}
