package fix

import (
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/touhidurabir/visor/internal/procs"
)

// supervisord 4.2.5's own messages, recorded on 2026-12-08.
const (
	ini          = "/opt/homebrew/etc/supervisor.d/queue-worker.ini"
	noCommand    = "Error: program section program:queue-worker does not specify a command in section 'program:queue-worker' (file: '" + ini + "')\nFor help, use /opt/homebrew/bin/supervisord -h"
	badHeader    = "Error: File contains no section headers.\nfile: '" + ini + "', line: 3\n'[program:queue-worker\\n'\nFor help, use /opt/homebrew/bin/supervisord -h"
	noLogDir     = "Error: The directory named as part of the path /nope/x.log does not exist in section 'program:queue-worker' (file: '" + ini + "')\nFor help, use /opt/homebrew/bin/supervisord -h"
	badUser      = "Error: Invalid user name nobodyatall in section 'program:queue-worker' (file: '" + ini + "')\nFor help, use /opt/homebrew/bin/supervisord -h"
	numprocs     = "Error: %(process_num) must be present within process_name when numprocs > 1 in section 'program:queue-worker' (file: '" + ini + "')"
	badNumber    = "Error: invalid literal for int() with base 10: 'abc' in section 'program:queue-worker' (file: '" + ini + "')"
	badChown     = `Error: Not permitted to chown /opt/homebrew/var/run/supervisor.sock to uid/gid (0, -1); adjust "sockchown" value in config file or on command line to values that the current user (penny) can successfully chown`
	inUse        = "Error: Another program is already listening on a port that one of our HTTP servers is configured to use.  Shut this program down first before starting supervisord."
	logNotMine   = "    self.stream = open(filename, mode)\nPermissionError: [Errno 13] Permission denied: '/opt/homebrew/var/log/supervisord.log'"
	brewNetwork  = "curl: (6) Could not resolve host: ghcr.io\nError: Failed to download resource \"supervisor\""
	brewLocked   = "Error: A `brew upgrade` process has already locked /opt/homebrew/Cellar/supervisor.\nPlease wait for it to finish or terminate it to continue." // Homebrew's exceptions.rb
	brewNotMine  = "Error: The following directories are not writable by your user:\n/opt/homebrew/share/man"                                                       // Homebrew's diagnostic.rb
	brewDiskFull = "Error: No space left on device @ rb_sysopen - /opt/homebrew/Cellar/x"
)

func TestExplain(t *testing.T) {
	for _, c := range []struct {
		name       string
		f          Failure
		title, why string
		do         string
		action     Action
		arg        string
	}{
		{name: "no command", f: Failure{Fix: Start, ConfigCheck: noCommand},
			title: "Fix the config, then start again", why: "The program “queue-worker” has no command, so supervisord doesn’t know what to run.",
			do: "Add a command line to queue-worker.ini.", action: OpenConfig, arg: ini},
		{name: "broken header", f: Failure{Fix: Start, ConfigCheck: badHeader},
			title: "Fix the config, then start again", why: "supervisord can’t read line 3 of queue-worker.ini. Every program starts with a line like [program:name].",
			do: "Fix that line.", action: OpenConfig, arg: ini},
		{name: "no log folder", f: Failure{Fix: Start, ConfigCheck: noLogDir},
			title: "Fix the config, then start again", why: "The program “queue-worker” writes its log to /nope, and that folder doesn’t exist.",
			do: "Create the folder, or change the path in queue-worker.ini.", action: OpenConfig, arg: ini},
		{name: "unknown user", f: Failure{Fix: Start, ConfigCheck: badUser},
			title: "Fix the config, then start again", why: "The program “queue-worker” runs as the user “nobodyatall”, and there is no such user.",
			do: "Change or remove the user line in queue-worker.ini.", action: OpenConfig, arg: ini},
		{name: "copies with one name", f: Failure{Fix: Start, ConfigCheck: numprocs},
			title: "Fix the config, then start again", why: "The program “queue-worker” runs several copies, and they all have the same name.",
			do: "Add process_name=%(program_name)s_%(process_num)02d to queue-worker.ini.", action: OpenConfig, arg: ini},
		{name: "another mistake", f: Failure{Fix: Start, ConfigCheck: badNumber},
			title: "Fix the config, then start again", why: "supervisord can’t use a setting of “queue-worker”: invalid literal for int() with base 10: 'abc'",
			do: "Correct it in queue-worker.ini.", action: OpenConfig, arg: ini},
		{name: "a mistake in supervisord.conf", f: Failure{Fix: Start, ConfigCheck: "Error: Invalid user name x in section 'supervisord' (file: '/opt/homebrew/etc/supervisord.conf')", Facts: Facts{Config: "/opt/homebrew/etc/supervisord.conf"}},
			title: "Fix the config, then start again", why: "supervisord runs as the user “x”, and there is no such user.",
			do: "Change or remove the user line in /opt/homebrew/etc/supervisord.conf, with a text editor.", action: Retry},
		{name: "chown", f: Failure{Fix: Start, Output: badChown},
			title: "Fix the config, then start again", why: "supervisord.conf gives the socket to another user (chown=), which only the administrator can do.",
			do: "Remove the chown= line under [unix_http_server].", action: Retry},
		{name: "in use", f: Failure{Fix: Start, Output: inUse},
			title: "Something else uses its socket or port", why: "Another program, usually a second supervisord, is listening there already.",
			do: "Stop that one first, then check again.", action: Retry},
		{name: "another one runs", f: Failure{Fix: Start, Output: inUse, Facts: Facts{Others: []procs.Supervisord{{Proc: procs.Proc{PID: 4120, UID: 0}}}}},
			title: "Another supervisord is already running", why: "It belongs to root and has process number 4120.",
			do: "Use that one, or stop it first. Two would run every program twice.", action: Retry},
		{name: "log", f: Failure{Fix: Start, Output: logNotMine},
			title: "supervisord can’t write its files", why: "/opt/homebrew/var/log/supervisord.log belongs to somebody else. That happens when it was started with sudo before.",
			do: "Start again, and Visor moves it aside first.", action: Retry},
		{name: "network", f: Failure{Fix: Setup, Output: brewNetwork, Err: errors.New("exit status 1")},
			title: "Homebrew couldn’t download it", why: "This Mac couldn’t reach Homebrew’s download server.",
			do: "Check your internet connection or VPN, then try again.", action: Retry},
		{name: "locked", f: Failure{Fix: Setup, Output: brewLocked, Err: errors.New("exit status 1")},
			title: "Homebrew is busy", why: "Another brew command is running, and only one can work at a time.",
			do: "Wait for it to finish, then try again.", action: Retry},
		{name: "not writable", f: Failure{Fix: Setup, Output: brewNotMine, Err: errors.New("exit status 1"), Facts: Facts{BrewOwner: "sam"}},
			title: "Homebrew isn’t yours to use", why: "Its folders belong to sam.",
			do: "Ask sam to install supervisor, or follow Homebrew’s own advice in the details.", action: Retry},
		{name: "disk", f: Failure{Fix: Setup, Output: brewDiskFull, Err: errors.New("exit status 1"), Facts: Facts{DiskFree: 12 << 20}},
			title: "The disk is full", why: "Only 12 MB are free.",
			do: "Make some room, then try again.", action: Retry},
		{name: "unknown", f: Failure{Fix: Setup, Step: "Install it with Homebrew", Output: "Error: the sky fell", Err: errors.New("exit status 1")},
			title: "That didn’t work", why: "Visor doesn’t know this one.",
			do: "The full output is in the details. Copy it to look it up or to ask for help.", action: Retry},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := Explain(c.f)
			if e.Title != c.title || e.Why != c.why || e.Do != c.do || e.Action != c.action || e.Arg != c.arg {
				t.Errorf("got  %+v", e)
			}
			if e.What == "" || e.Details == "" {
				t.Errorf("no What or no Details: %+v", e)
			}
		})
	}
	if e := Explain(Failure{Fix: Start, ConfigCheck: noCommand}); e.What != "Visor started supervisord, and it stopped straight away." {
		t.Error(e.What)
	}
	if e := Explain(Failure{Fix: Setup, Output: brewNetwork}); e.What != "Homebrew stopped while downloading supervisor." {
		t.Error(e.What)
	}
}

func TestExplainPrefersTheConfigCheck(t *testing.T) {
	e := Explain(Failure{Fix: Start, Output: "==> Successfully started `supervisor`", Log: inUse, ConfigCheck: noCommand})
	if e.Action != OpenConfig || !strings.Contains(e.Details, "does not specify a command") {
		t.Errorf("%+v", e)
	}
}

func TestExplainFindsTheReasonInTheLog(t *testing.T) {
	e := Explain(Failure{Fix: Start, Output: "==> Successfully started `supervisor`", Log: "2026 INFO x\n" + inUse})
	if e.Title != "Something else uses its socket or port" || !strings.Contains(e.Details, "Successfully started") || !strings.Contains(e.Details, inUse) {
		t.Errorf("%+v", e)
	}
}

func TestExplainHidesSecrets(t *testing.T) {
	out := "environment=KEY=\"s3cret\"\npassword = s3cret\n" +
		"Error: Format string 'KEY=\"s3cret %(x)s\"' for 'program:q.environment' contains names ('x') which cannot be expanded in section 'program:q' (file: '/a/q.ini')\n" +
		"Error: Unexpected end of key/value pairs in value 'KEY=\"s3cret' in section 'program:q' (file: '/a/q.ini')"
	for _, f := range []Failure{{Fix: Setup, Output: out, Err: os.ErrInvalid}, {Fix: Start, ConfigCheck: out}, {Fix: Start, Log: out, Journal: out}} {
		e := Explain(f)
		if all := e.Title + e.What + e.Why + e.Do + e.Arg + e.Details; strings.Contains(all, "s3cret") {
			t.Errorf("a secret is shown: %s", all)
		}
	}
}
