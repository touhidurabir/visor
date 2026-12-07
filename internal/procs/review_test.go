package procs

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/touhidurabir/visor/internal/config"
)

// Ways a running supervisord looks in the process list. Missing one means
// a second is started beside it.
func TestUsingFindsEveryStyle(t *testing.T) {
	dir := t.TempDir()
	conf := filepath.Join(dir, "Client - App", "supervisord.conf")
	venv := filepath.Join(dir, "My Env", "bin")
	for p, body := range map[string]string{conf: "", venv + "/python": "", venv + "/supervisord": ""} {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	nowhere := func(int) string { return dir } // [supervisord] directory= moved it
	for _, cmd := range []string{
		"/usr/bin/python3 /usr/bin/supervisord -c " + conf,
		"/usr/bin/python3 /usr/bin/supervisord -c " + conf + " -n",
		"/usr/bin/python3 /usr/bin/supervisord -nc " + conf,
		"/usr/bin/python3 /usr/bin/supervisord --configuration=" + conf,
		"/usr/bin/python3 -m supervisor.supervisord -c " + conf,
		venv + "/python " + venv + "/supervisord -c " + conf,
		"supervisord -c Client - App/supervisord.conf",
		"supervisord -c supervisord.conf", // from a folder it has left since
	} {
		if got := Using([]Proc{{PID: 9, Command: cmd}}, conf, nowhere); len(got) != 1 {
			t.Errorf("not found: %s", cmd)
		}
	}
	for _, cmd := range []string{
		"/usr/bin/vim " + venv + "/supervisord",
		"/usr/bin/python3 /usr/bin/supervisord -c " + conf + ".old",
		"/usr/bin/python3 /usr/bin/supervisord -c /srv" + conf,
		"tail -f " + conf,
	} {
		if got := Using([]Proc{{PID: 9, Command: cmd}}, conf, nowhere); len(got) != 0 {
			t.Errorf("found although it isn't one: %s", cmd)
		}
	}
}

// An app opened from Finder has no LANG, and ps then garbles what isn't
// ASCII.
func TestListKeepsNamesThatArentASCII(t *testing.T) {
	for _, v := range []string{"LANG", "LC_ALL", "LC_CTYPE"} {
		t.Setenv(v, "")
	}
	cmd := exec.Command("/bin/sh", "-c", "while :; do sleep 0.1; done", "mü-«x»")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	for range 50 {
		ps, err := List(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range ps {
			if p.PID == cmd.Process.Pid && strings.HasSuffix(p.Command, "mü-«x»") {
				return
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Error("the name came back garbled")
}

func TestLeftRunningOrdinaryCases(t *testing.T) {
	dir := t.TempDir()
	me := os.Getuid()
	bash, env := filepath.Join(dir, "run.sh"), filepath.Join(dir, "job")
	for p, first := range map[string]string{bash: "#!/bin/bash -e\n", env: "#!/usr/bin/env python3\n"} {
		if err := os.WriteFile(p, []byte(first), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	body := "[program:worker]\ncommand=/opt/x/worker\n[program:mine]\ncommand=/opt/x/mine --queue a\n[program:php]\ncommand=/usr/bin/php artisan x\n[program:bash]\ncommand=" + bash + " --fast\n[program:env]\ncommand=" + env + "\n[program:queue]\ncommand=php artisan queue:work\ndirectory=/srv/app\n"
	if err := os.WriteFile(filepath.Join(dir, "a.ini"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	inv, err := config.LoadInventory(config.Discovery{IncludeGlobs: []string{dir + "/*.ini"}})
	if err != nil {
		t.Fatal(err)
	}
	ps := []Proc{
		{PID: 2, PPID: 1, UID: me, Command: "/opt/x/worker"},
		{PID: 3, PPID: 1, UID: me, Command: "/bin/bash -e " + bash + " --fast"},
		{PID: 4, PPID: 1, UID: me, Command: "python3 " + env},
		{PID: 5, PPID: 1, UID: me + 1, Command: "php artisan queue:work"}, // its folder is hidden: it could be ours
		{PID: 6, PPID: 1, UID: me, Command: "php artisan queue:work"},     // mine, in another folder
		{PID: 8, PPID: 1, UID: me, Command: "/opt/x/mine --queue a"},
		{PID: 9, PPID: 1, UID: me, Command: "/usr/bin/php artisan x"}, // any project's
		{PID: 7, PPID: 1, UID: me, Command: "/bin/sh " + bash + " --fast"},
	}
	cwd := func(pid int) string { return map[int]string{6: "/srv/other"}[pid] }
	got := map[int]string{}
	for _, l := range LeftRunning(ps, Programs(inv), cwd) {
		got[l.PID] = l.Program
	}
	if len(got) != 5 || got[8] != "mine" || got[2] != "worker" || got[3] != "bash" || got[4] != "env" || got[5] != "queue" {
		t.Errorf("%v", got)
	}
}

// Visor never ends a program by force, even when its config would.
func TestStopSignalIsNeverKill(t *testing.T) {
	for _, v := range []string{"KILL", "SIGKILL", "9", "kill"} {
		if s := signalOf(v); s != syscall.SIGTERM {
			t.Errorf("%s = %v", v, s)
		}
	}
}

// A command that is a pipe is never opened: that would wait for a writer.
func TestScriptLineLeavesAPipeAlone(t *testing.T) {
	pipe := filepath.Join(t.TempDir(), "pipe")
	if err := syscall.Mkfifo(pipe, 0o600); err != nil {
		t.Fatal(err)
	}
	got := make(chan string, 1)
	go func() { got <- scriptLine([]string{pipe}) }()
	select {
	case s := <-got:
		if s != "" {
			t.Error(s)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("it waits for the pipe")
	}
}

// Only a command line that names supervisord is worth looking up files for.
func TestSupervisordsLooksUpNothingElse(t *testing.T) {
	var asked []string
	old := isFile
	isFile = func(p string) bool { asked = append(asked, p); return old(p) }
	t.Cleanup(func() { isFile = old })
	Supervisords([]Proc{{PID: 2, Command: "/net/host/a b c"}})
	if len(asked) != 0 {
		t.Errorf("looked up %q", asked)
	}
	Supervisords([]Proc{{PID: 3, Command: "/x y/bin/supervisord -c /z.conf"}})
	if len(asked) == 0 {
		t.Error("the one that names it wasn't looked up")
	}
}

// Two projects each have a supervisord.conf. One that was started with the
// bare name and works elsewhere now could be either's.
func TestUsingOnlyGuessesByName(t *testing.T) {
	dir := t.TempDir()
	conf := filepath.Join(dir, "b", "supervisord.conf")
	if err := os.MkdirAll(filepath.Dir(conf), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(conf, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	cwd := func(pid int) string { return map[int]string{2: "/", 4: filepath.Dir(conf)}[pid] }
	got := map[int]bool{}
	for _, s := range Using([]Proc{
		{PID: 2, Command: "supervisord -c supervisord.conf"},
		{PID: 3, Command: "supervisord -c supervisord.conf"}, // hidden folder
		{PID: 4, Command: "supervisord -c supervisord.conf"},
		{PID: 5, Command: "supervisord -c " + conf},
	}, conf, cwd) {
		got[s.PID] = s.Guess
	}
	if len(got) != 4 || !got[2] || !got[3] || got[4] || got[5] {
		t.Errorf("guessed: %v", got)
	}
}

// The same command in another project's folder is that project's.
func TestLeftRunningLeavesOtherProjectsAlone(t *testing.T) {
	const node = "/Users/x/.nvm/versions/node/v20/bin/node"
	progs := []Program{
		{Name: "a", Command: node + " server.js", Dir: "/srv/a"},
		{Name: "nodir", Command: node + " other.js"},
		{Name: "bin", Command: "/opt/x/worker", Dir: "/srv/a"},
		{Name: "full", Command: "php /srv/a/artisan", Dir: "/srv/a"},
	}
	me := os.Getuid()
	got := map[int]string{}
	for _, l := range LeftRunning([]Proc{
		{PID: 2, PPID: 1, UID: me, Command: node + " server.js"},
		{PID: 3, PPID: 1, UID: me, Command: node + " server.js"},
		{PID: 4, PPID: 1, UID: me, Command: node + " other.js"},
		{PID: 5, PPID: 1, UID: me, Command: "/opt/x/worker"},
		{PID: 6, PPID: 1, UID: me, Command: "/opt/x/worker"},
		{PID: 7, PPID: 1, UID: me, Command: "php /srv/a/artisan"},
	}, progs, func(pid int) string {
		return map[int]string{2: "/srv/a", 3: "/srv/b", 4: "/srv/b", 5: "/srv/a", 6: "/srv/b", 7: "/"}[pid]
	}) {
		got[l.PID] = l.Program
	}
	if len(got) != 3 || got[2] != "a" || got[5] != "bin" || got[7] != "full" {
		t.Errorf("%v", got)
	}
}

// Homebrew's Python shows up as the app inside its framework.
func TestLeftRunningMacPython(t *testing.T) {
	const app = "/opt/homebrew/Cellar/python@3.13/3.13.1/Frameworks/Python.framework/Versions/3.13/Resources/Python.app/Contents/MacOS/Python"
	left := LeftRunning([]Proc{
		{PID: 2, PPID: 1, Command: app + " /srv/a/job.py --x"},
		{PID: 3, PPID: 1, Command: app + " /srv/a/run"},
		{PID: 4, PPID: 1, Command: app + " /srv/other.py"},
	}, []Program{{Name: "job", Command: "python3 /srv/a/job.py --x"}, {Name: "run", Command: "/srv/a/run", Script: "/venv/bin/python /srv/a/run"}},
		func(int) string { return "/" })
	if len(left) != 2 || left[0].Program != "job" || left[1].Program != "run" {
		t.Errorf("%+v", left)
	}
}
