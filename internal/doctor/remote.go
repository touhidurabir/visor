package doctor

import (
	"fmt"
	"slices"
	"strings"
)

// RemoteFacts are what a connection attempt found out about a server.
// Empty fields were not reached (an earlier step failed).
type RemoteFacts struct {
	Server  string // the server's name in Visor
	Login   string // user@host:port
	HostKey string // SHA256 fingerprint ("" when the SSH step failed)
	// SSHError is why the SSH login failed ("" when it worked).
	SSHError string
	// HostKeyChanged: the key differs from the one on file (refused).
	HostKeyChanged bool
	KnownHostsFix  string // the command to remove the old key

	// Bridge: the helper started (python found, sudo accepted when on).
	BridgeError string
	BridgeUser  string   // who the helper runs as (root with sudo)
	Groups      []string // the SSH user's groups (when the helper ran without sudo)
	Python      string

	Sudo     bool // Use sudo is on
	ReadOnly bool // the server is set to Read only
	Systemd  bool // the server runs systemd, which can start supervisord
	// SudoResult: "accepted", "nopasswd", "refused", "needs-password",
	// "not-allowed", "needs-tty", "unconfirmed" or "" (sudo off or not reached).
	SudoResult string

	ConfigPath  string
	ConfigError string
	Chown       string // [unix_http_server] chown=

	Socket       string // unix:/path or tcp:host:port
	Via          string // forward, bridge, sudo ("" when not reached)
	SocketError  string
	SocketDenied bool
	// SocketStopped: nothing listens, so supervisord isn't running.
	SocketStopped bool
	SocketOwner   string
	SocketGroup   string
	SocketMode    string // 0700
	Service       string // systemd unit: supervisor (Debian) or supervisord

	IncludeDir string
	// IncludeFiles are the configs found there, for a command that names them.
	IncludeFiles    []string
	Files           int
	FilesUnreadable int
	// IncludeChecked: the helper looked at IncludeDir. IncludeWritable:
	// its user may add files there; IncludeGroup is the folder's group.
	IncludeChecked  bool
	IncludeWritable bool
	IncludeMissing  bool
	IncludeGroup    string

	Version      string
	VersionError string
}

// Report row statuses.
const (
	RowOK      = "ok"
	RowWarning = "warning"
	RowError   = "error"
	RowInfo    = "info"
	RowSkipped = "skipped"
)

// ReportRow is one line of a server's capability report.
type ReportRow struct {
	ID     string
	Title  string
	Status string
	Detail string
	Fix    []FixStep
	// Action is what Visor can do about it when the person asks: one of the
	// Act constants, or "".
	Action string
}

// What Visor can do from a report.
const (
	ActUseSudo = "use-sudo"
	ActStart   = "start"
	ActCreate  = "create-folder"
)

// root reports whether the helper works as root, so it may start the
// service and create the folder.
func (f RemoteFacts) root() bool { return f.Sudo || f.BridgeUser == "root" }

// asRoot is a change only root can make: on a Read only server none, and
// without root Use sudo comes first.
func (f RemoteFacts) asRoot(action string) string {
	switch {
	case f.ReadOnly:
		return ""
	case !f.root():
		return ActUseSudo
	}
	return action
}

// Blocked reports whether a report stops the tab from working (no
// connection to supervisord), so the tab opens on the report.
func Blocked(rows []ReportRow) bool {
	for _, r := range rows {
		if r.Status == RowError {
			return true
		}
	}
	return false
}

// RemoteReport turns facts into the report rows, in order: SSH, sudo, config,
// socket, configs readable, configs writable, version.
func RemoteReport(f RemoteFacts) []ReportRow {
	var rows []ReportRow
	skip := func(id, title string) ReportRow {
		return ReportRow{ID: id, Title: title, Status: RowSkipped, Detail: "Not checked: an earlier step failed."}
	}

	ssh := ReportRow{ID: "ssh", Title: "SSH login"}
	switch {
	case f.HostKeyChanged:
		ssh.Status = RowError
		ssh.Detail = "The server's host key changed since it was trusted. Visor refuses the connection: it may not be the same server."
		ssh.Fix = []FixStep{{Text: "If you know why the key changed (the server was rebuilt), remove the old key, then Test again to trust the new one:", Command: f.KnownHostsFix}}
	case f.SSHError != "":
		ssh.Status = RowError
		ssh.Detail = f.SSHError
	default:
		ssh.Status = RowOK
		ssh.Detail = "Logged in as " + f.Login + ". Host key " + f.HostKey + "."
	}
	rows = append(rows, ssh)
	if ssh.Status != RowOK {
		return append(rows, skip("sudo", "sudo"), skip("config", "supervisord.conf"), skip("socket", "supervisord's socket"),
			skip("read", "Configs readable"), skip("write", "Configs writable"), skip("version", "supervisord version"))
	}

	sudo := ReportRow{ID: "sudo", Title: "sudo"}
	switch {
	case !f.Sudo:
		sudo.Status, sudo.Detail = RowInfo, "Use sudo is off: Visor works as "+loginUser(f.Login)+"."
	case f.SudoResult == "accepted":
		sudo.Status, sudo.Detail = RowOK, "sudo accepted the password. Visor asks once per connection."
	case f.SudoResult == "nopasswd":
		sudo.Status, sudo.Detail = RowOK, "sudo works without a password (NOPASSWD)."
	case f.SudoResult == "refused":
		sudo.Status, sudo.Detail = RowError, "sudo didn't accept the password. Visor won't try it again until you change it, so it can't lock the account."
		sudo.Fix = []FixStep{{Text: "Check the sudo password in this server's settings (it can differ from the SSH password)."}}
		sudo.Action = ActUseSudo
	case f.SudoResult == "needs-password":
		sudo.Status, sudo.Detail = RowError, "sudo asked for a password and none is saved."
		sudo.Fix = []FixStep{{Text: "Enter the sudo password in this server's settings."}}
		sudo.Action = ActUseSudo
	case f.SudoResult == "not-allowed":
		sudo.Status, sudo.Detail = RowError, loginUser(f.Login)+" may not use sudo on this server."
		sudo.Fix = []FixStep{{Text: "Turn Use sudo off and let " + loginUser(f.Login) + " use the socket through a group (below), or ask the server's admin to allow sudo."}}
	case f.SudoResult == "needs-tty":
		sudo.Status, sudo.Detail = RowError, "sudo on this server requires a terminal (Defaults requiretty), which Visor doesn't open."
		sudo.Fix = []FixStep{{Text: "Ask the server's admin to allow sudo without a terminal for this user:", Command: "Defaults:" + loginUser(f.Login) + " !requiretty"}}
	case f.SudoResult == "unconfirmed":
		sudo.Status, sudo.Detail = RowError, "sudo was given the password but didn't answer. Visor won't send it again until you check it."
	case f.BridgeError != "":
		sudo.Status, sudo.Detail = RowError, f.BridgeError
	default:
		sudo.Status, sudo.Detail = RowOK, "sudo works."
	}
	rows = append(rows, sudo)
	if f.BridgeError != "" && (!f.Sudo || sudo.Status == RowOK) {
		rows = append(rows, ReportRow{ID: "helper", Title: "Python on the server", Status: RowError, Detail: f.BridgeError,
			Fix: []FixStep{{Text: "Visor reads the server's files with Python, which comes with supervisord. Install python3 if it was removed:", Command: "sudo apt install python3"}}})
	}
	if sudo.Status == RowError || f.BridgeError != "" {
		return append(rows, skip("config", "supervisord.conf"), skip("socket", "supervisord's socket"),
			skip("read", "Configs readable"), skip("write", "Configs writable"), skip("version", "supervisord version"))
	}

	conf := ReportRow{ID: "config", Title: "supervisord.conf"}
	if f.ConfigError != "" {
		conf.Status, conf.Detail = RowError, f.ConfigError
		conf.Fix = []FixStep{{Text: "Install supervisor on the server, or set the config's path under Advanced in this server's settings:", Command: "sudo apt install supervisor"}}
		if !f.Sudo {
			conf.Fix = append(conf.Fix, FixStep{Text: "If the file is there but only root can read it, turn on Use sudo."})
		}
		return append(rows, conf, skip("socket", "supervisord's socket"), skip("read", "Configs readable"),
			skip("write", "Configs writable"), skip("version", "supervisord version"))
	}
	conf.Status, conf.Detail = RowOK, f.ConfigPath
	rows = append(rows, conf)

	sock := ReportRow{ID: "socket", Title: "supervisord's socket"}
	switch {
	case f.SocketDenied:
		sock.Status = RowError
		sock.Detail = fmt.Sprintf("%s belongs to %s (group %s, mode %s), so %s can't open it.", strings.TrimPrefix(f.Socket, "unix:"), f.SocketOwner, f.SocketGroup, f.SocketMode, loginUser(f.Login))
		sock.Fix = append([]FixStep{{Text: "Turn on Use sudo in this server's settings, or let " + loginUser(f.Login) + " in through a group:"}},
			GroupFix(SocketFacts{
				User: loginUser(f.Login), Owner: f.SocketOwner, Service: f.Service, Chown: f.Chown,
				Member: slices.Contains(f.Groups, ChownGroup(f.Chown)), Active: slices.Contains(f.Groups, ChownGroup(f.Chown)), Remote: true,
			}).Steps...)
		if !f.Sudo {
			sock.Action = ActUseSudo
		}
	case f.SocketError != "":
		sock.Status, sock.Detail = RowError, f.SocketError
		sock.Fix = []FixStep{{Text: "Start supervisord on the server:", Command: "sudo systemctl start " + f.Service}}
		if f.SocketStopped && f.Systemd {
			sock.Action = f.asRoot(ActStart)
		}
	default:
		sock.Status = RowOK
		switch f.Via {
		case "forward":
			sock.Detail = "Forwarded over SSH as " + loginUser(f.Login) + "; nothing runs on the server."
		case "bridge":
			sock.Detail = "Reached through Visor's helper (SSH forwarding is off on the server)."
		case "sudo":
			sock.Detail = "Reached through sudo."
		}
	}
	rows = append(rows, sock)

	read := ReportRow{ID: "read", Title: "Configs readable"}
	switch {
	case f.Files == 0:
		read.Status, read.Detail = RowInfo, "No config files in "+f.IncludeDir+" yet."
	case f.FilesUnreadable > 0:
		read.Status = RowWarning
		read.Detail = fmt.Sprintf("%d of %d files in %s can't be read by %s.", f.FilesUnreadable, f.Files, f.IncludeDir, f.BridgeUser)
		if !f.Sudo {
			read.Fix = []FixStep{{Text: "Turn on Use sudo to read them."}}
			read.Action = ActUseSudo
		}
	default:
		read.Status = RowOK
		read.Detail = fmt.Sprintf("%d %s in %s.", f.Files, plural(f.Files, "file", "files"), f.IncludeDir)
	}
	rows = append(rows, read)
	rows = append(rows, writeRow(f))

	ver := ReportRow{ID: "version", Title: "supervisord version"}
	switch {
	case sock.Status != RowOK:
		ver = skip("version", "supervisord version")
	case f.VersionError != "":
		ver.Status, ver.Detail = RowError, f.VersionError
	default:
		ver.Status, ver.Detail = RowOK, f.Version
	}
	return append(rows, ver)
}

func loginUser(login string) string {
	if u, _, ok := strings.Cut(login, "@"); ok && u != "" {
		return u
	}
	return "this user"
}

// writeRow says whether Visor can add and change configs in the include
// folder, as the helper's user, and how to allow it.
func writeRow(f RemoteFacts) ReportRow {
	row := ReportRow{ID: "write", Title: "Configs writable"}
	who := f.BridgeUser
	if who == "" {
		who = loginUser(f.Login)
	}
	switch {
	case !f.IncludeChecked || f.IncludeDir == "":
		row.Status, row.Detail = RowInfo, "supervisord.conf names no include folder, so there's nowhere to add configs."
	case f.IncludeMissing:
		row.Status, row.Detail = RowWarning, f.IncludeDir+" doesn't exist on the server yet."
		row.Fix = []FixStep{{Text: "Create it on the server:", Command: "sudo mkdir " + shellQuote(f.IncludeDir)}}
		if SafeFolder(f.IncludeDir, f.ConfigPath, "") {
			row.Action = f.asRoot(ActCreate)
		}
	case f.IncludeWritable && f.Sudo:
		row.Status, row.Detail = RowOK, "Visor adds and changes configs in "+f.IncludeDir+" through sudo."
	case f.IncludeWritable:
		row.Status, row.Detail = RowOK, who+" can add and change configs in "+f.IncludeDir+"."
	default:
		row.Status, row.Detail = RowWarning, who+" can't write "+f.IncludeDir+", so configs are read only. Processes and logs work as usual."
		row.Fix = RemoteWriteFix(who, f)
		if !f.Sudo {
			row.Action = ActUseSudo
		}
	}
	return row
}

// RemoteWriteFix is how to let user change configs in the server's include
// folder: turn on Use sudo, or let a group user is in write the folder and
// the configs in it (the folder's own group unless that is root's, else
// supervisor).
func RemoteWriteFix(user string, f RemoteFacts) []FixStep {
	if f.Sudo {
		return []FixStep{{Text: "Even root can't write it: the folder may be on a read-only file system. Check it on the server."}}
	}
	if !SafeFolder(f.IncludeDir, f.ConfigPath, "") {
		return []FixStep{{Text: "Turn on Use sudo in this server's settings."}, {Text: unsafeFolderText}}
	}
	group := f.IncludeGroup
	if group == "" || group == "root" {
		group = supervisorGroup
	}
	args, named := folderArgs(f.IncludeDir, f.IncludeFiles)
	steps := []FixStep{{Text: "Turn on Use sudo in this server's settings, or let " + user + " write the folder through the " + group + " group:"}}
	member := slices.Contains(f.Groups, group)
	if !member {
		steps = append(steps, FixStep{Text: "Add " + user + " to the group (it's created if it isn't there).", Command: fmt.Sprintf("sudo groupadd -f %s && sudo usermod -aG %s %s", shellQuote(group), shellQuote(group), quoteUser(user))})
	}
	text := "Let the group write the folder and the configs in it."
	if !named {
		text = "Let the group write the folder. Then do the same for the configs in it that " + user + " should change."
	}
	steps = append(steps, FixStep{Text: text, Command: "sudo chgrp -h " + shellQuote(group) + " " + args + " && sudo chmod g+w " + args})
	if !member {
		steps = append(steps, FixStep{Text: "Then reconnect to the server, so the new group applies."})
	}
	return steps
}
