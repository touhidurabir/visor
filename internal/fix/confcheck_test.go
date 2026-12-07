package fix

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// testConf writes a supervisord.conf with one include file and returns it.
func testConf(t *testing.T, program string) (conf, include string) {
	t.Helper()
	dir := t.TempDir()
	conf, include = filepath.Join(dir, "supervisord.conf"), filepath.Join(dir, "conf.d", "a.ini")
	if err := os.Mkdir(filepath.Dir(include), 0o700); err != nil {
		t.Fatal(err)
	}
	main := "[unix_http_server]\nfile=" + dir + "/s.sock\n[supervisord]\nlogfile=" + dir + "/s.log\npidfile=" + dir + "/s.pid\nchildlogdir=" + dir + "\n[include]\nfiles=" + dir + "/conf.d/*.ini\n"
	for p, body := range map[string]string{conf: main, include: program} {
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return conf, include
}

func realSupervisord(t *testing.T) string {
	t.Helper()
	bin, err := exec.LookPath("supervisord")
	if err != nil {
		t.Skip("supervisord not installed")
	}
	if _, _, ran := func() (string, bool, bool) {
		c, _ := testConf(t, "")
		return CheckConfig(context.Background(), bin, c, filepath.Dir(c))
	}(); !ran {
		t.Skip("this supervisord has no Python first line")
	}
	return bin
}

func TestCheckConfig(t *testing.T) {
	bin := realSupervisord(t)
	for name, c := range map[string]struct{ program, says string }{
		"good":       {"[program:a]\ncommand=/bin/cat\n", ""},
		"no command": {"[program:a]\nnumprocs=1\n", "does not specify a command"},
		"header":     {"[program:a\ncommand=/bin/cat\n", "no section headers"},
		"log folder": {"[program:a]\ncommand=/bin/cat\nstdout_logfile=/nope/x.log\n", "does not exist"},
		"user":       {"[program:a]\ncommand=/bin/cat\nuser=nobodyatall\n", "Invalid user name"},
	} {
		t.Run(name, func(t *testing.T) {
			conf, _ := testConf(t, c.program)
			out, ok, ran := CheckConfig(context.Background(), bin, conf, filepath.Dir(conf))
			if !ran || ok != (c.says == "") || !strings.Contains(out, c.says) {
				t.Errorf("out %q, ok %v, ran %v", out, ok, ran)
			}
			got, _ := filepath.Glob(filepath.Join(filepath.Dir(conf), "*"))
			if len(got) != 2 {
				t.Errorf("the check left files: %v", got)
			}
		})
	}
}

// Visor's environment isn't supervisord's: a name only supervisord has
// doesn't make the config wrong.
func TestCheckConfigDoesNotJudgeEnvironmentNames(t *testing.T) {
	bin := realSupervisord(t)
	conf, _ := testConf(t, "[program:a]\ncommand=/bin/cat %(ENV_ONLY_SUPERVISORD_HAS_IT)s\n")
	if out, _, ran := CheckConfig(context.Background(), bin, conf, filepath.Dir(conf)); ran {
		t.Errorf("judged it: %s", out)
	}
}

func TestCheckConfigRunsOnlyPython(t *testing.T) {
	dir := t.TempDir()
	conf, _ := testConf(t, "")
	for name, first := range map[string]string{"shell": "#!/bin/sh", "nothing": "", "missing python": "#!/nope/python3"} {
		bin := filepath.Join(dir, "supervisord")
		if err := os.WriteFile(bin, []byte(first+"\ntouch "+dir+"/ran\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		if _, _, ran := CheckConfig(context.Background(), bin, conf, filepath.Dir(conf)); ran {
			t.Errorf("%s: ran", name)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "ran")); err == nil {
		t.Error("the script itself ran")
	}
	if _, _, ran := CheckConfig(context.Background(), filepath.Join(dir, "nope"), conf, dir); ran {
		t.Error("a missing supervisord ran")
	}
}
