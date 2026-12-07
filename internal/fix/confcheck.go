package fix

import (
	"bufio"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// checkScript reads a config the way supervisord does at its start and
// stops there: no program runs and no file is made.
const checkScript = `import sys
from supervisor.options import ServerOptions
ServerOptions().realize(["-c", sys.argv[1]])`

const checkTimeout = 10 * time.Second

// otherEnv is supervisord refusing a %(ENV_X)s. Its environment isn't
// Visor's, so that says nothing about the config.
var otherEnv = regexp.MustCompile(`contains names \([^)]*ENV_[^)]*\) which cannot be expanded`)

// CheckConfig asks supervisord's own parser about the config at conf, with
// the Python the supervisord file names in its first line. out is what it
// says is wrong. ran is false when it couldn't be asked: that is no verdict.
func CheckConfig(ctx context.Context, supervisord, conf string) (out string, ok, ran bool) {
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
	cmd := exec.CommandContext(ctx, python[0], append(python[1:], "-c", checkScript, conf)...)
	cmd.Dir = dir
	cmd.WaitDelay = time.Second
	b, err := cmd.CombinedOutput()
	out = strings.TrimSpace(string(b))
	switch {
	case err == nil:
		return out, true, true
	case ctx.Err() != nil || !strings.Contains("\n"+out, "\nError: ") || otherEnv.MatchString(out):
		return out, false, false // it didn't get as far as judging the config
	}
	return out, false, true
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
