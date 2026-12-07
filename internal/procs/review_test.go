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
