package doctor

import (
	"fmt"
	"strings"
	"testing"
)

func TestSafeFolder(t *testing.T) {
	const home = "/Users/penny"
	for _, c := range []struct {
		dir, conf string
		want      bool
	}{
		{"/opt/homebrew/etc/supervisor.d", "/opt/homebrew/etc/supervisord.conf", true},
		{"/usr/local/etc/supervisor.d", "/usr/local/etc/supervisord.conf", true},
		{"/etc/supervisor/conf.d", "/etc/supervisor/supervisord.conf", true},
		{"/etc/supervisord.d", "/etc/supervisord.conf", true},
		{"/Users/penny/app/conf", "/Users/penny/app/supervisord.conf", true},
		{"", "/etc/supervisord.conf", false},
		{"conf.d", "/etc/supervisord.conf", false},
		{"/", "/etc/supervisord.conf", false},
		{"/srv", "/srv/x/supervisord.conf", false},
		{"/etc", "/opt/x/supervisord.conf", false},
		{"/etc/", "/opt/x/supervisord.conf", false},
		{"/etc/supervisor/../", "/opt/x/supervisord.conf", false},
		{"/private/etc", "/opt/x/supervisord.conf", false},
		{"/usr/local/etc", "/opt/x/supervisord.conf", false},
		{"/opt/homebrew/etc", "/opt/x/supervisord.conf", false},
		{"/usr/local", "/opt/x/supervisord.conf", false},
		{"/opt/homebrew", "/opt/x/supervisord.conf", false},
		{home, "/opt/x/supervisord.conf", false},
		{"/srv/app", "/srv/app/supervisord.conf", false}, // beside the config: other files too
	} {
		if got := SafeFolder(c.dir, c.conf, home); got != c.want {
			t.Errorf("SafeFolder(%q, %q) = %v, want %v", c.dir, c.conf, got, c.want)
		}
	}
}

func TestFolderCommandNamesFilesNotEverything(t *testing.T) {
	const dir, conf = "/opt/homebrew/etc/supervisor.d", "/opt/homebrew/etc/supervisord.conf"
	got := FolderCommand(dir, conf, "/Users/penny", []string{dir + "/a.ini", dir + "/b c.ini"})
	if want := `sudo chown -h "$(whoami)" ` + dir + " " + dir + "/a.ini '" + dir + "/b c.ini'"; got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	if got := FolderCommand("/opt/homebrew/etc", conf, "/Users/penny", nil); got != "" {
		t.Errorf("the config's own folder: %q, want no command", got)
	}
	// A file of another include glob isn't in the folder: left out.
	if got := FolderCommand(dir, conf, "", []string{"/etc/passwd"}); strings.Contains(got, "passwd") {
		t.Error(got)
	}
	var many []string
	for i := range maxNamedFiles + 1 {
		many = append(many, fmt.Sprintf("%s/%d.ini", dir, i))
	}
	if got := FolderCommand(dir, conf, "", many); got != `sudo chown -h "$(whoami)" `+dir {
		t.Errorf("many files: %q, want the folder alone", got)
	}
}

func allCommands(steps []FixStep) string {
	var b strings.Builder
	for _, s := range steps {
		b.WriteString(s.Command + "\n")
	}
	return b.String()
}

func TestRemoteWriteFixNeverRecursive(t *testing.T) {
	f := RemoteFacts{ConfigPath: "/etc/supervisor/supervisord.conf", IncludeDir: "/etc/supervisor/conf.d",
		IncludeFiles: []string{"/etc/supervisor/conf.d/a.conf"}, IncludeGroup: "root"}
	steps := RemoteWriteFix("deploy", f)
	if c := allCommands(steps); strings.Contains(c, " -R") ||
		!strings.Contains(c, "sudo chgrp -h supervisor /etc/supervisor/conf.d /etc/supervisor/conf.d/a.conf") ||
		!strings.Contains(c, "sudo chmod g+w /etc/supervisor/conf.d /etc/supervisor/conf.d/a.conf") {
		t.Errorf("commands:\n%s", c)
	}
	// files=*.ini beside the config: its folder holds other system files.
	f.ConfigPath, f.IncludeDir, f.IncludeFiles = "/etc/supervisord.conf", "/etc", []string{"/etc/a.ini"}
	steps = RemoteWriteFix("deploy", f)
	if c := allCommands(steps); strings.TrimSpace(c) != "" || !strings.Contains(steps[len(steps)-1].Text, unsafeFolderText) {
		t.Errorf("unsafe folder: %+v", steps)
	}
	if !strings.Contains(steps[0].Text, "Use sudo") {
		t.Errorf("Use sudo is still a way: %+v", steps)
	}
}

func TestWritableFixRefusesSystemFolder(t *testing.T) {
	steps := WritableFix(FolderFacts{Dir: "/etc", Conf: "/etc/supervisord.conf", User: "ana", Member: true, Active: true})
	if len(steps) != 1 || steps[0].Command != "" || steps[0].Text != unsafeFolderText {
		t.Errorf("%+v", steps)
	}
}

// A group or user from a config or a server stays one word when the command
// is pasted.
func TestNamesInCommandsAreQuoted(t *testing.T) {
	const bad = "x$(touch y)"
	all := allCommands(GroupFix(SocketFacts{User: bad, Chown: "root:" + bad}).Steps) +
		allCommands(GroupFix(SocketFacts{User: bad}).Steps) +
		allCommands(WritableFix(FolderFacts{Dir: "/etc/supervisor/conf.d", User: bad, Group: bad})) +
		allCommands(RemoteWriteFix(bad, RemoteFacts{ConfigPath: "/etc/supervisor/supervisord.conf", IncludeDir: "/etc/supervisor/conf.d", IncludeGroup: bad}))
	if strings.Contains(strings.ReplaceAll(all, "'"+bad+"'", ""), bad) {
		t.Errorf("not quoted:\n%s", all)
	}
	if c := allCommands(GroupFix(SocketFacts{Chown: "root:ops"}).Steps); !strings.Contains(c, "usermod -aG ops $USER") {
		t.Errorf("%s", c)
	}
}
