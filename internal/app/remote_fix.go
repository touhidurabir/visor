package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/touhidurabir/visor/internal/config"
	"github.com/touhidurabir/visor/internal/doctor"
	"github.com/touhidurabir/visor/internal/fix"
	"github.com/touhidurabir/visor/internal/remote"
	"github.com/touhidurabir/visor/internal/settings"
)

// What a server's report can do about what it found, each after the person
// said yes to it: turn on Use sudo, start supervisord, and create the
// folder for programs.

var (
	errServerBusy = errors.New("Visor is already working on this server") //nolint:staticcheck // shown as a sentence
	errSudoFirst  = errors.New("turn on Use sudo first: only root can do this on the server")
	errNotShown   = errors.New("something changed on the server. Check again first")
)

// fixTimeout bounds one action on a server: its helper waits 60 seconds for
// systemctl.
const fixTimeout = 100 * time.Second

// beginFix takes the one place for an action on a server.
func (s *RemoteService) beginFix(id string) (done func(), err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fixing[id] {
		return nil, errServerBusy
	}
	s.fixing[id] = true
	return func() {
		s.mu.Lock()
		delete(s.fixing, id)
		s.mu.Unlock()
	}, nil
}

// EnableSudo turns on Use sudo for a server. kind says where the password
// comes from (settings.SudoSameAsSSH, SudoOwn or SudoNone). The password is
// tried once, in the check that the report shows: the setting and the
// password are kept only when sudo accepts it.
func (s *RemoteService) EnableSudo(id, kind, password string) (ReportView, error) {
	if kind != settings.SudoSameAsSSH && kind != settings.SudoOwn && kind != settings.SudoNone {
		return ReportView{}, fmt.Errorf("bad kind of sudo password %q", kind)
	}
	if kind == settings.SudoOwn && password == "" {
		return ReportView{}, &settings.FieldError{Field: "sudoPassword", Msg: "Enter the sudo password."}
	}
	done, err := s.beginFix(id)
	if err != nil {
		return ReportView{}, err
	}
	defer done()
	sv, err := s.find(id)
	if err != nil {
		return ReportView{}, err
	}
	sv.UseSudo, sv.SudoPassword = true, kind
	in := ServerInput{Server: sv, Password: SecretInput{Keep: true}, KeyPassphrase: SecretInput{Keep: true}, SudoPassword: SecretInput{Keep: kind != settings.SudoOwn, Value: password}}
	sec, sudo, err := s.secretsFor(in)
	if err != nil {
		return ReportView{}, err
	}
	rep, key := s.probe(context.Background(), sv, sec, sudo, s.hk)
	s.remember(rep, key)
	if !sudoWorks(rep) {
		return rep, nil // its sudo row says why; nothing is kept
	}
	if err := s.keepSudo(in); err != nil && !errors.Is(err, settings.ErrNoKeyring) {
		return rep, err
	}
	s.mu.Lock()
	s.reports[id] = rep
	s.mu.Unlock()
	if t, err := s.hub.Tab(id); err == nil && t.RT.Remote() {
		t.RT.SetServer(sv)
		_ = t.RT.Reconnect() // through sudo from now on; the report says what doesn't work
	}
	return rep, nil
}

func sudoWorks(rep ReportView) bool {
	for _, r := range rep.Rows {
		if r.ID == "sudo" {
			return r.Status == doctor.RowOK
		}
	}
	return false
}

// keepSudo saves the setting and the password, or keeps both in memory for
// a server connected without saving.
func (s *RemoteService) keepSudo(in ServerInput) error {
	id := in.Server.ID
	s.mu.Lock()
	u, unsaved := s.unsaved[id]
	if unsaved {
		defer s.mu.Unlock()
		u.server = in.Server
		s.unsaved[id] = u
		if in.SudoPassword.Keep {
			return nil
		}
		return settings.SetServerSecret(u.k, id, settings.SecretSudo, in.SudoPassword.Value)
	}
	s.mu.Unlock()
	_, err := s.Save(in)
	return err
}

// asRoot connects to the server and runs do with its helper, when the
// server may be changed and the helper works as root. d is its
// supervisord.conf as it is now.
func (s *RemoteService) asRoot(id string, do func(ctx context.Context, b *remote.Bridge, d config.Discovery) error) (settings.Server, error) {
	sv, err := s.find(id)
	if err != nil {
		return sv, err
	}
	if sv.ReadOnly {
		return sv, ErrServerReadOnly
	}
	ctx, cancel := context.WithTimeout(context.Background(), fixTimeout)
	defer cancel()
	k, _ := s.keychainFor(id)
	c, sess, err := dialServer(ctx, sv, k, s.hk)
	if err != nil {
		return sv, err
	}
	defer func() {
		sess.files.Close()
		_ = c.Close()
	}()
	b, err := sess.files.Bridge(ctx)
	if err != nil {
		return sv, err
	}
	if b.Hello().UID != 0 && !sv.UseSudo {
		return sv, errSudoFirst
	}
	paths := config.PathsFor("linux")
	if sv.ConfigPath != "" {
		paths = []string{sv.ConfigPath}
	}
	d, err := config.DiscoverFS(remote.BridgeFS{T: sess.files}, paths)
	if err != nil {
		return sv, err
	}
	// What the person was shown is what this is about.
	s.mu.Lock()
	seen, ok := s.reports[id]
	s.mu.Unlock()
	if !ok || seen.conf != d.ConfigPath || seen.IncludeDir != includeDirOf(d) {
		return sv, errNotShown
	}
	return sv, do(ctx, b, d)
}

func includeDirOf(d config.Discovery) string {
	if len(d.IncludeGlobs) == 0 {
		return ""
	}
	return dirOf(d.IncludeGlobs[0])
}

func dirOf(p string) string {
	i := strings.LastIndex(p, "/")
	if i <= 0 {
		return "/"
	}
	return p[:i]
}

// StartSupervisord starts supervisord's service on the server and checks
// again. Why it didn't start is in the report's Failures.
func (s *RemoteService) StartSupervisord(id string) (ReportView, error) {
	done, err := s.beginFix(id)
	if err != nil {
		return ReportView{}, err
	}
	defer done()
	if t, err := s.hub.Tab(id); err == nil && t.RT.Remote() {
		// Visor starts it: "supervisord is back" isn't somebody else's doing.
		defer t.RT.recordAct(expectation{daemon: true}, minRestartGrace)()
	}
	var st remote.UnitState
	_, err = s.asRoot(id, func(ctx context.Context, b *remote.Bridge, d config.Discovery) error {
		var err error
		st, err = b.StartUnit(ctx, d.ConfigPath)
		return err
	})
	if err != nil {
		return ReportView{}, err
	}
	rep, err := s.Recheck(id)
	if err != nil {
		return rep, err
	}
	if rowOf(rep, "socket").Status == doctor.RowError {
		e := startFailure(st, rep.conf)
		rep.Failures = map[string]fix.Explanation{"socket": e}
		s.mu.Lock()
		s.reports[id] = rep
		s.mu.Unlock()
		return rep, nil
	}
	if t, err := s.hub.Tab(id); err == nil && t.RT.Remote() {
		_ = t.RT.Reconnect()
	}
	return rep, nil
}

func rowOf(rep ReportView, id string) doctor.ReportRow {
	for _, r := range rep.Rows {
		if r.ID == id {
			return r
		}
	}
	return doctor.ReportRow{}
}

// startFailure words why the service didn't start. Its text comes from the
// server, so it never offers more than trying again.
func startFailure(st remote.UnitState, conf string) fix.Explanation {
	var e fix.Explanation
	switch {
	case st.Unit == "" && st.State == "running":
		e = fix.Explanation{Title: "supervisord runs, but can’t be reached", What: "Visor started nothing: a supervisord with this config runs already.",
			Why: "Its socket is gone. A second one would run every program twice.", Do: "Restart the service on the server when its programs may stop.", Details: "A process with this config is in the server’s process list."}
	case st.Unit == "":
		e = fix.Explanation{Title: "There is no service to start", What: "Visor started nothing.",
			Why: "systemd on this server has no service named supervisor or supervisord.", Do: "Start supervisord the way it was set up there.", Details: "systemctl knows neither supervisor nor supervisord."}
	default:
		e = fix.Explain(fix.Failure{Fix: fix.Start, Journal: strings.Join(st.Journal, "\n"), Facts: fix.Facts{Config: conf}})
		e.Details = "systemctl is-active " + st.Unit + ": " + st.State + "\n" + e.Details
	}
	e.Action, e.Arg, e.Commands = fix.Retry, "", ""
	return e
}

// CreateFolder creates the folder the server's programs go in, the one the
// report showed, and checks again.
func (s *RemoteService) CreateFolder(id string) (ReportView, error) {
	done, err := s.beginFix(id)
	if err != nil {
		return ReportView{}, err
	}
	defer done()
	_, err = s.asRoot(id, func(ctx context.Context, b *remote.Bridge, d config.Discovery) error {
		dir := includeDirOf(d)
		if !doctor.SafeFolder(dir, d.ConfigPath, "") {
			return errors.New("that folder isn’t one Visor creates")
		}
		if err := b.CreateDir(ctx, dir); err != nil {
			return fmt.Errorf("%s wasn’t created: %w", dir, err)
		}
		return nil
	})
	if err != nil {
		return ReportView{}, err
	}
	return s.Recheck(id)
}
