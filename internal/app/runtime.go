package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/touhidurabir/visor/internal/activity"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/touhidurabir/visor/internal/config"
	"github.com/touhidurabir/visor/internal/issues"
	"github.com/touhidurabir/visor/internal/monitor"
	"github.com/touhidurabir/visor/internal/notify"
	"github.com/touhidurabir/visor/internal/settings"
	"github.com/touhidurabir/visor/internal/supervisor"
	"github.com/touhidurabir/visor/internal/usage"
)

// Events sent to the frontend.
const (
	// EventOverview carries an OverviewView after every poll and action.
	EventOverview = "visor:overview"
	// EventIssueOpened carries an IssueView for each newly opened issue.
	EventIssueOpened = "visor:issue-opened"
	// EventSettings carries a SettingsView after every settings save, so
	// every window (main, menu-bar popover) applies the new appearance.
	EventSettings = "visor:settings"
	// EventNotifications carries a NotificationsView whenever Visor's own
	// notification list changes.
	EventNotifications = "visor:notifications"
	// EventTabs carries the ids of the open server tabs, in order, when one
	// opens or closes (the popover's sections follow it).
	EventTabs = "visor:tabs"
)

func init() {
	application.RegisterEvent[OverviewView](EventOverview)
	application.RegisterEvent[IssueView](EventIssueOpened)
	application.RegisterEvent[SettingsView](EventSettings)
	application.RegisterEvent[NotificationsView](EventNotifications)
	application.RegisterEvent[[]string](EventTabs)
	application.RegisterEvent[ActivityView](EventActivity)
}

const (
	// actionTimeout bounds one user action, including waiting for
	// processes to start or stop.
	actionTimeout = 2 * time.Minute
	// minActionGrace is the least time after a user action during which
	// the changes it caused are still taken as the user's.
	minActionGrace = 5 * time.Second
	// minRestartGrace is the same for a supervisord restart, which stops
	// every process (up to each one's stopwaitsecs) before coming back.
	minRestartGrace = 30 * time.Second
	// rpcTimeout bounds quick calls made outside the poll loop.
	rpcTimeout = 5 * time.Second
	// exitReasonTimeout bounds reading supervisord's main log for why a
	// process exited. The tracker waits on it, so it is short.
	exitReasonTimeout = time.Second
	// exitLogTail is how much of the main log's end is read for exit lines.
	exitLogTail = 64 << 10
	// exitLineSlack is how far an exit line's time may be from the
	// process's stop time (whole seconds) and still be that exit.
	exitLineSlack = 2 * time.Second
	// notifyWindow is how long after a notification about a process (or
	// supervisord) another of the same kind about it is held back.
	notifyWindow = 60 * time.Second
	// stopSendWait is how long Stop waits for notifications in flight. A
	// stuck notification centre could otherwise hold up quitting for the
	// 20 s of Wails' own timeouts.
	stopSendWait = 2 * time.Second
)

// ErrNotSetUp is this computer's connection while Visor is used with remote
// servers only (settings.RemoteOnly) and no supervisord answers here.
var ErrNotSetUp = errors.New("supervisord isn't set up on this computer")

// localProbeWait is how long a supervisord gets to answer before this
// computer counts as not set up (it holds up the launch).
const localProbeWait = 2 * time.Second

// noteNotHere closes the issues of processes that the supervisord Visor
// switched to does not run.
const noteNotHere = "not in this supervisord"

// StateDir is where Visor keeps its state: $VISOR_STATE_DIR if set,
// otherwise ~/Library/Application Support/Visor.
func StateDir() (string, error) {
	if d := os.Getenv("VISOR_STATE_DIR"); d != "" {
		return d, nil
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("find the state folder: %w", err)
	}
	return filepath.Join(base, "Visor"), nil
}

// WailsEmit sends an event to every window of the running Wails app.
func WailsEmit(name string, data any) {
	if a := application.Get(); a != nil {
		a.Event.Emit(name, data)
	}
}

// RuntimeOptions configures a Runtime.
type RuntimeOptions struct {
	// ConfigPath is supervisord.conf from VISOR_CONFIG. It overrides
	// Settings.ConfigPath; "" uses the setting (and "" there auto-discovers).
	ConfigPath string
	StateDir   string // where settings, issues, history, loaded.json and watch.json live
	// Settings are the saved preferences; the zero value means the defaults.
	Settings settings.Settings
	// Interval, when > 0, replaces Settings.PollInterval until settings are
	// next applied, without its limits (tests poll faster than 1s).
	Interval time.Duration
	// Keychain holds the supervisord password for a username saved in
	// Settings. nil means no saved password (tests never use the real one).
	Keychain settings.Keychain
	// Emit sends an event to the frontend; nil drops events. WailsEmit in
	// the app, a recorder in tests.
	Emit func(name string, data any)
	// Notifier shows a native notification for each new issue that the
	// notification settings and watched configs allow. nil sends none.
	Notifier notify.Sender
	// Remote, when set, makes this Runtime manage supervisord on a server
	// (StateDir is then that server's folder). nil is this computer.
	Remote *RemoteSource
	// Usage measures CPU and memory in place of this computer or the
	// server's bridge (tests). nil picks by Remote.
	Usage usage.Sampler
}

// remoteFileCheck is how often a server's config files are re-read: each
// check is a round trip over SSH, so not every poll.
const remoteFileCheck = 10 * time.Second

// reconnectWait bounds how long Reconnect waits for the first poll.
const reconnectWait = 5 * time.Second

// Runtime wires discovery, the supervisord client, the monitor, the issue
// tracker and the config watcher together, and turns every monitor update
// into frontend events. Services share one Runtime.
//
// A connection (client, monitor, watcher and their goroutines) is rebuilt
// by Reconnect and by settings that change how Visor connects. The issue
// store and tracker live as long as the Runtime.
//
// Locking: life serialises Start, Stop, Reconnect and ApplySettings, and is
// never held while waiting on a poll. mu is a leaf lock. It is never held
// while calling the tracker, the watcher, the monitor or supervisord,
// because the tracker calls back into the Runtime (configOf, expectedExit,
// autorestart, exitReasons) under its own lock.
type Runtime struct {
	opts  RuntimeOptions
	watch *watchStore
	// saver saves configs only the administrator can write, for Visor's own
	// window (nil for a server's tab).
	saver *adminSaver

	life    sync.Mutex
	started bool
	stopped bool
	parent  context.Context

	// applyMu makes config writes, applies, removals and daemon restarts
	// run one at a time, whichever window or the tray asked (ConfigService
	// and ServerService share it). Take it before mu, never inside it.
	applyMu sync.Mutex

	mu       sync.Mutex
	prefs    settings.Settings
	cancel   context.CancelFunc // ends the current connection
	ctx      context.Context    // the current connection's context
	first    chan struct{}      // closed when the current connection's first poll is handled
	d        config.Discovery
	connErr  error // no usable connection: no config, or no socket
	storeErr error
	client   *supervisor.Client
	mon      *monitor.Monitor
	store    *issues.Store
	tracker  *issues.Tracker
	watcher  *config.Watcher
	inv      config.Inventory
	changes  config.ChangeSet
	last     monitor.Update
	version  string
	// failedPolls counts consecutive unreachable polls, for health.
	failedPolls int
	// lastConfig is the config the previous connection used; it outlives
	// disconnect. pruneAbsent is set when a rebuild connects to a
	// different config, until its first reachable snapshot closes the
	// issues of processes this supervisord does not run (M4).
	lastConfig  string
	pruneAbsent bool
	// session is the server connection (nil on this computer); filesAt is
	// when its files were last checked.
	session *RemoteSession
	link    *remoteLink
	filesAt time.Time
	// confirmKey is the flagged files (changed, added, removed, uncertain)
	// supervisord was last asked about, at confirmedAt (confirmFlagged).
	confirmKey  string
	confirmedAt time.Time
	// server is the saved server after an edit (SetServer); nil until then.
	server *settings.Server
	// Activity: the log, this connection's deriver, Visor's own actions and
	// the notifications waiting to be grouped.
	actStore  *activity.Store
	deriver   *activity.Deriver
	visorActs []*visorAct
	actBatch  *activityBatch

	wg sync.WaitGroup

	// limiter holds back repeat notifications; sends counts notifications
	// in flight, which Stop waits for, up to sendWait.
	limiter  *notify.Limiter
	sends    sync.WaitGroup
	sendWait time.Duration
	// inbox is Visor's own notification list, with read state.
	inbox *notify.Inbox

	// usage is every process's last hour of CPU and memory; it outlives
	// reconnects.
	usage *usage.History
	// size is the machine's cores and memory once read (machineSize).
	sizeMu sync.Mutex
	size   usage.Machine
}

// NewRuntime returns a Runtime that does nothing until Start.
func NewRuntime(o RuntimeOptions) *Runtime {
	if o.Emit == nil {
		o.Emit = func(string, any) {}
	}
	prefs := o.Settings
	if prefs.PollInterval == 0 && prefs.RetentionDays == 0 && prefs.Appearance == "" {
		prefs = settings.Defaults()
	}
	prefs = prefs.Clamp()
	if o.Interval > 0 {
		prefs.PollInterval = o.Interval
	}
	var saver *adminSaver
	if o.Remote == nil {
		saver = realAdminSaver()
	}
	return &Runtime{
		saver: saver,
		opts:  o, prefs: prefs, watch: newWatchStore(o.StateDir), ctx: context.Background(),
		limiter: notify.NewLimiter(notifyWindow), sendWait: stopSendWait,
		inbox: notify.OpenInbox(o.StateDir, time.Now),
		usage: usage.NewHistory(usagePoints),
	}
}

// Start opens the issue store, connects and starts polling. A missing
// config or socket is not an error: Overview reports it, so the app can
// still open and explain the fix. Start may be called once; later calls do
// nothing.
func (r *Runtime) Start(ctx context.Context) error {
	r.life.Lock()
	defer r.life.Unlock()
	if r.started {
		return nil
	}
	r.started, r.parent = true, ctx
	r.openStore()
	r.openActivity()
	r.connect()
	r.emitNotifications() // the menu-bar count from launch on
	return nil
}

// Stop ends the connection and waits for every poll goroutine to end, and
// for notifications in flight up to sendWait: a send that is still stuck
// after that finishes on its own (it only marks its issue Notified). It is
// safe to call more than once, and before Start. Reconnect does nothing
// afterwards.
func (r *Runtime) Stop() {
	r.life.Lock()
	defer r.life.Unlock()
	r.stopped = true
	r.stopActivity()
	r.disconnect()
	done := make(chan struct{})
	go func() {
		r.sends.Wait() // no poll is left to start another
		close(done)
	}()
	t := time.NewTimer(r.sendWait)
	defer t.Stop()
	select {
	case <-done:
	case <-t.C:
	}
}

// Reconnect drops the connection and builds a new one from the current
// settings: it re-discovers the config, reads the Keychain password, makes
// a new client and monitor, and emits a fresh overview. It then waits for
// the first poll (up to reconnectWait), so the overview it leaves behind
// says whether supervisord answered.
func (r *Runtime) Reconnect() error {
	r.life.Lock()
	if err := r.reconnectLocked(); err != nil {
		r.life.Unlock()
		return err
	}
	r.mu.Lock()
	first, ctx := r.first, r.ctx
	r.mu.Unlock()
	r.life.Unlock()

	r.emitOverview()
	t := time.NewTimer(reconnectWait)
	defer t.Stop()
	select {
	case <-first:
	case <-ctx.Done():
	case <-t.C:
	}
	return nil
}

// reconnectLocked rebuilds the connection. Caller holds life.
func (r *Runtime) reconnectLocked() error {
	switch {
	case r.stopped:
		return errors.New("cannot reconnect: Visor is quitting")
	case !r.started:
		return errors.New("cannot reconnect: Visor has not started yet")
	}
	r.disconnect()
	r.openStore() // retry a store that failed to open
	r.connect()
	return nil
}

// Settings returns the settings in use.
func (r *Runtime) Settings() settings.Settings {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.prefs
}

// ApplySettings puts s (clamped) into use. A change to how Visor connects
// (the config path or username), or reconnect, rebuilds the connection as
// Reconnect does; the poll interval and crash-loop thresholds apply in
// place. A new retention deletes nothing until the next launch opens the
// store, or compactIssues runs. Before Start, s is only kept for Start.
func (r *Runtime) ApplySettings(s settings.Settings, reconnect bool) error {
	s = s.Clamp()
	r.life.Lock()
	r.mu.Lock()
	old := r.prefs
	r.prefs = s
	mon, tracker := r.mon, r.tracker
	r.mu.Unlock()
	running := r.started && !r.stopped
	// This computer's config path and username mean nothing on a server.
	connChanged := r.opts.Remote == nil && (r.configPathOf(old) != r.configPathOf(s) || old.Username != s.Username || old.RemoteOnly != s.RemoteOnly)
	if !running || (!reconnect && !connChanged) {
		defer r.life.Unlock()
		if !running {
			return nil
		}
		if mon != nil {
			mon.SetInterval(s.PollInterval)
		}
		if tracker != nil {
			tracker.SetRules(rulesOf(s))
		}
		return nil
	}
	r.life.Unlock()
	return r.Reconnect()
}

// compactIssues deletes closed issues and history older than s's
// retention. Only an explicit, confirmed action calls it (R27).
func (r *Runtime) compactIssues(s settings.Settings) error {
	r.mu.Lock()
	store := r.store
	r.mu.Unlock()
	if store == nil {
		return nil
	}
	if err := store.Compact(s.Retention()); err != nil {
		return fmt.Errorf("saved, but cannot clear issues older than %d days: %w", s.RetentionDays, err)
	}
	return nil
}

// configPathOf is the config Visor uses with s: VISOR_CONFIG wins.
func (r *Runtime) configPathOf(s settings.Settings) string {
	if r.opts.ConfigPath != "" {
		return r.opts.ConfigPath
	}
	return s.ConfigPath
}

// Connection is the config in use (or, before discovery succeeds, the one
// asked for) and supervisord's address from it ("" if it has none).
func (r *Runtime) Connection() (configPath, address string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	configPath = r.d.ConfigPath
	if configPath == "" {
		configPath = r.configPathOf(r.prefs)
	}
	return configPath, transportAddress(r.d.Transport)
}

// transportAddress describes where t connects: a socket path or a URL.
func transportAddress(t supervisor.Transport) string {
	switch t := t.(type) {
	case nil:
		return ""
	case supervisor.UnixTransport:
		return t.Path
	case supervisor.TCPTransport:
		return "http://" + t.Addr
	}
	return t.URL()
}

func rulesOf(s settings.Settings) issues.Rules {
	r := issues.DefaultRules
	r.CrashLoopRestarts, r.CrashLoopWindow = s.CrashLoop.Restarts, s.CrashLoop.Window
	return r
}

// openStore opens the issue store if it is not open. Caller holds life.
func (r *Runtime) openStore() {
	r.mu.Lock()
	open, retention := r.store != nil, r.prefs.Retention()
	r.mu.Unlock()
	if open {
		return
	}
	store, err := issues.OpenStore(r.opts.StateDir, retention)
	var tracker *issues.Tracker
	if err != nil {
		err = fmt.Errorf("cannot open the issue history in %s: %w", r.opts.StateDir, err)
	} else {
		// One tracker for the Runtime's life, like the store: what it
		// remembers (user actions in flight, a user's shutdown, restarts
		// counted toward a crash loop, who closed what) must outlive a
		// reconnect, and a Resolve racing a rebuild must not land in a
		// tracker that is about to be dropped.
		r.mu.Lock()
		rules := rulesOf(r.prefs)
		r.mu.Unlock()
		tracker = issues.NewTracker(store, rules, issues.Programs{
			ConfigOf:     r.configOf,
			ExpectedExit: r.expectedExit,
			Autorestart:  r.autorestart,
			ExitReasons:  r.exitReasons,
		}, time.Now)
	}
	r.mu.Lock()
	r.store, r.tracker, r.storeErr = store, tracker, err
	r.mu.Unlock()
}

// connect builds a connection from the current settings and starts
// polling. Caller holds life, after disconnect (or at Start).
func (r *Runtime) connect() {
	r.mu.Lock()
	prefs, tracker := r.prefs, r.tracker
	ctx, cancel := context.WithCancel(r.parent)
	first := make(chan struct{})
	r.ctx, r.cancel, r.first = ctx, cancel, first
	r.mu.Unlock()

	remoteOnly := r.opts.Remote == nil && prefs.RemoteOnly
	fail := func(d config.Discovery, err error) {
		if remoteOnly {
			err = ErrNotSetUp
		}
		r.mu.Lock()
		r.d, r.connErr = d, err
		r.mu.Unlock()
		close(first) // no poll will come
	}
	var d config.Discovery
	var err error
	var link *remoteLink
	if src := r.opts.Remote; src != nil {
		cur, _ := r.remoteServer()
		sess, cerr := src.Connect(ctx, cur)
		if cerr != nil {
			fail(config.Discovery{ConfigPath: cur.ConfigPath}, cerr)
			return
		}
		// The client and file reads go through the link, so a reconnect
		// can swap the SSH session under them.
		link = newLink(sess)
		r.mu.Lock()
		r.session, r.link = sess, link
		r.mu.Unlock()
		d = sess.Discovery
		d.Transport, d.FS = link, link
	} else if d, err = config.Resolve(r.configPathOf(prefs)); err != nil {
		fail(d, err)
		return
	}
	if d.Transport == nil {
		fail(d, fmt.Errorf("%s defines no socket or port: add an [unix_http_server] section with file= set", d.ConfigPath))
		return
	}
	savedPass := ""
	if prefs.Username != "" && r.opts.Keychain != nil && r.opts.Remote == nil {
		if savedPass, err = settings.Password(r.opts.Keychain, d.ConfigPath); err != nil {
			fail(d, fmt.Errorf("%w. %s, or enter the password again in Settings", err, unlockHint()))
			return
		}
	}
	var copts []supervisor.Option
	savedUser := prefs.Username
	if r.opts.Remote != nil {
		savedUser = "" // a server uses its own config's [supervisorctl] credentials
	}
	if user, pass := settings.Credentials(savedUser, savedPass, d.Username, d.Password); user != "" {
		copts = append(copts, supervisor.WithBasicAuth(user, pass))
	}
	client := supervisor.New(d.Transport, copts...)
	if remoteOnly {
		probe, done := context.WithTimeout(ctx, localProbeWait)
		_, err := client.GetState(probe)
		done()
		if err != nil {
			client.Close()
			fail(d, err)
			return
		}
		// It answers: this computer is in use from now on. Only that changes
		// in the file: another page may have saved meanwhile.
		r.mu.Lock()
		r.prefs.RemoteOnly = false
		prefs = r.prefs
		r.mu.Unlock()
		if err := settings.Update(r.opts.StateDir, func(s *settings.Settings) { s.RemoteOnly = false }); err != nil {
			log.Printf("visor: %v", err) // the next launch asks again
		}
	}
	inv, _ := config.LoadInventory(d)
	r.mu.Lock()
	if r.lastConfig != "" && r.lastConfig != d.ConfigPath {
		r.pruneAbsent = true
	}
	r.lastConfig = d.ConfigPath
	r.mu.Unlock()
	watcher := config.NewWatcher(d, r.opts.StateDir)
	if tracker != nil {
		tracker.SetRules(rulesOf(prefs))
	}
	mon := monitor.New(client, prefs.PollInterval)

	r.mu.Lock()
	r.d, r.client, r.inv, r.watcher, r.mon = d, client, inv, watcher, mon
	r.filesAt = time.Now()
	r.deriver = activity.NewDeriver()
	r.mu.Unlock()

	updates, unsubscribe := mon.Subscribe()
	if s := r.usageSampler(); s != nil {
		r.wg.Add(1)
		go r.sampleUsage(ctx, first, s)
	}
	if link != nil {
		r.wg.Add(1)
		go r.watchLink(ctx, link, r.opts.Remote)
	}
	r.wg.Add(2)
	go func() {
		defer r.wg.Done()
		mon.Run(ctx)
	}()
	go func() {
		defer r.wg.Done()
		defer unsubscribe()
		once := sync.OnceFunc(func() { close(first) })
		defer once()             // Run ended before a poll was handled
		for u := range updates { // closed when Run returns
			r.handle(u)
			once()
		}
	}()
}

// disconnect ends the current connection, waits for its goroutines and
// forgets everything learned from it. Caller holds life.
func (r *Runtime) disconnect() {
	r.mu.Lock()
	cancel, client, sess, link := r.cancel, r.client, r.session, r.link
	r.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	r.wg.Wait()
	if client != nil {
		client.Close()
	}
	switch {
	case link != nil:
		link.close() // its current session (a reconnect may have swapped it)
	case sess != nil && sess.Close != nil:
		sess.Close()
	}
	r.mu.Lock()
	r.session, r.link = nil, nil
	r.cancel, r.client, r.mon, r.watcher = nil, nil, nil, nil // the tracker and store stay
	r.d, r.connErr = config.Discovery{}, nil
	r.inv, r.changes, r.last = config.Inventory{}, config.ChangeSet{}, monitor.Update{}
	r.version, r.failedPolls, r.confirmKey = "", 0, ""
	r.mu.Unlock()
}

// handle applies one monitor update and tells the frontend.
func (r *Runtime) handle(u monitor.Update) {
	r.mu.Lock()
	base, d, client, tracker, watcher := r.ctx, r.d, r.client, r.tracker, r.watcher
	needVersion := u.Snapshot.Reachable && r.version == ""
	// A server's files are re-read every remoteFileCheck, not every poll.
	checkFiles := r.opts.Remote == nil || time.Since(r.filesAt) >= remoteFileCheck
	if checkFiles {
		r.filesAt = time.Now()
	}
	inv, changes := r.inv, r.changes
	r.mu.Unlock()

	var invErr, changesErr error
	if checkFiles {
		inv, invErr = config.LoadInventory(d)
		if watcher != nil {
			changes, changesErr = watcher.Check()
		}
	}
	for _, ev := range u.Events {
		if ev.Kind == monitor.Reconnected { // the daemon may have been upgraded
			needVersion = u.Snapshot.Reachable
		}
	}
	version := ""
	if needVersion {
		ctx, cancel := context.WithTimeout(base, rpcTimeout)
		version, _ = client.GetSupervisorVersion(ctx)
		cancel()
	}

	r.mu.Lock()
	if invErr == nil {
		r.inv = inv
	}
	if changesErr == nil {
		r.changes = changes
	}
	if version != "" {
		r.version = version
	}
	switch {
	case u.Snapshot.Reachable:
		r.failedPolls = 0
	case !u.Snapshot.At.IsZero() && !errors.Is(u.Snapshot.Err, supervisor.ErrShutdownState):
		// Counted like the tracker does: a restart in progress stays a
		// warning, not an error.
		r.failedPolls++
	}
	r.last = u
	prune := r.pruneAbsent && u.Snapshot.Reachable
	if prune {
		r.pruneAbsent = false
	}
	r.mu.Unlock()

	var res issues.Result
	if tracker != nil {
		res = tracker.ApplyAll(u) // after the inventory refresh, so configOf sees new files
		if prune {
			tracker.CloseAbsent(u.Snapshot.Processes, noteNotHere)
		}
	}
	r.recordActivity(u, d, changes, checkFiles && changesErr == nil, res)
	r.emitOverview()
	for _, is := range res.Opened {
		iv := toIssueView(is)
		iv.Server = r.ID()
		r.opts.Emit(EventIssueOpened, iv)
	}
	r.notifyIssues(res, tracker)
	// Then, after any alerts, ask supervisord about flagged files. The page
	// saw the change first (an open editor reloads the file), then sees what
	// it said. A failed ask is retried at the next recheck.
	if checkFiles && changesErr == nil && u.Snapshot.Reachable {
		if asked, _ := r.confirmFlagged(base, client, changes, false); asked {
			r.emitOverview()
		}
	}
}

// notifyOpened is notifyIssues for issues that just opened.
func (r *Runtime) notifyOpened(opened []issues.Issue, tracker *issues.Tracker) {
	r.notifyIssues(issues.Result{Opened: opened}, tracker)
}

// notifyIssues turns what one update changed into notifications. Each
// opened or repeated issue that the settings and watched configs allow
// goes into Visor's own list (the inbox), always, and is shown as a macOS
// banner at most once per process and kind every notifyWindow (one that
// could not be shown does not count). supervisord answering again after
// being unreachable adds a read note. Sending happens in the background,
// so a slow notification centre never holds up the poll loop; a shown
// banner marks its issue Notified and refreshes the overview.
func (r *Runtime) notifyIssues(res issues.Result, tracker *issues.Tracker) {
	if len(res.Opened)+len(res.Repeated)+len(res.Closed) == 0 {
		return
	}
	r.mu.Lock()
	prefs := r.prefs.Notify
	r.mu.Unlock()
	sender := r.opts.Notifier
	now := time.Now()
	changed := false
	for _, is := range slices.Concat(res.Opened, res.Repeated) {
		if !notify.ShouldNotify(is, prefs, r.watch.watched(is.Config)) {
			continue
		}
		entry, err := r.inbox.Record(is)
		if err != nil {
			log.Printf("visor: %v", err)
		}
		changed = true
		if sender == nil || !r.limiter.Allow(is, now) {
			continue
		}
		msg := notify.Compose(is)
		if s, ok := r.remoteServer(); ok {
			// Notifications name the server, and a click opens its tab.
			msg.Title += " on " + s.Name
			msg.Headline += " on " + s.Name
			msg.Thread = s.ID + "/" + msg.Thread
			msg.Server, msg.Route = s.ID, IssuesRoute(s.ID)
		}
		r.sends.Add(1)
		go func() {
			defer r.sends.Done()
			if err := sender.Send(msg); err != nil {
				r.limiter.Release(is, now) // nothing was shown: do not hold back the next one
				if !errors.Is(err, notify.ErrUnavailable) && !errors.Is(err, notify.ErrNotAllowed) {
					log.Printf("visor: cannot show the notification for %s: %v", is.ID, err)
				}
				return
			}
			r.inbox.MarkShown(entry.ID)
			r.emitNotifications()
			if tracker != nil && tracker.MarkNotified(is.ID) == nil {
				r.emitOverview()
			}
		}()
	}
	for _, is := range res.Closed {
		if (is.Kind != issues.KindUnreachable && is.Kind != issues.KindHostDown) || !notify.ShouldNotify(is, prefs, true) {
			continue
		}
		if _, err := r.inbox.Recovered(is); err != nil {
			log.Printf("visor: %v", err)
		}
		changed = true
	}
	if changed {
		r.emitNotifications()
	}
}

// emitNotifications sends the notification list to the frontend.
func (r *Runtime) emitNotifications() {
	v := notificationsView(r.inbox)
	v.Server = r.ID()
	r.opts.Emit(EventNotifications, v)
}

func (r *Runtime) configOf(process string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if path, _, ok := r.inv.Lookup(process); ok {
		return path
	}
	if group, _, ok := strings.Cut(process, ":"); ok {
		if path, ok := r.inv.FileForGroup(group); ok {
			return path
		}
	}
	return ""
}

// program returns the [program:x] behind a process full name.
func (r *Runtime) program(process string) (config.Program, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, p, ok := r.inv.Lookup(process)
	return p, ok
}

func (r *Runtime) expectedExit(process string) []int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.inv.ExpectedExit(process)
}

func (r *Runtime) autorestart(process string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.inv.Autorestart(process)
}

// exitReasons reads supervisord's main log for why processes last exited.
// The tracker calls it at most once while applying the update in r.last.
func (r *Runtime) exitReasons() issues.ExitLookup {
	r.mu.Lock()
	base, client, procs := r.ctx, r.client, r.last.Snapshot.Processes
	r.mu.Unlock()
	if client == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(base, exitReasonTimeout)
	defer cancel()
	plog, err := client.RecentProcessLog(ctx, exitLogTail)
	if err != nil {
		return nil
	}
	return func(_ string, info supervisor.ProcessInfo) (issues.ExitReason, bool) {
		return exitReasonFrom(plog, info, procs)
	}
}

// exitReasonFrom picks the main log line that ended info's previous run.
// Exit lines name no group, so a name that procs has in two groups is
// never matched.
//
// With a stop time, it is the latest exit or stop line for its name within
// exitLineSlack of it. Without one, supervisord has never stopped this
// process: the daemon restarted (a reload) or its group was re-added (an
// update). Then it is the last exit or stop line for the name before the
// "spawned:" line of info's pid, provided no other spawn of the name came
// between them (which would mean the old daemon died without stopping it).
//
// A "stopped:" line means someone asked supervisord to stop the process,
// so the restart is Deliberate.
func exitReasonFrom(plog supervisor.ProcessLog, info supervisor.ProcessInfo, procs []supervisor.ProcessInfo) (issues.ExitReason, bool) {
	for _, p := range procs {
		if p.Name == info.Name && p.Group != info.Group {
			return issues.ExitReason{}, false
		}
	}
	reason := func(l supervisor.ExitLine) (issues.ExitReason, bool) {
		return issues.ExitReason{Desc: l.Desc, Status: l.Status, Expected: l.Expected, Deliberate: l.Stopped}, true
	}
	if !info.Stop.IsZero() {
		for _, l := range slices.Backward(plog.Exits) {
			if d := l.At.Sub(info.Stop); l.Name == info.Name && d.Abs() <= exitLineSlack {
				return reason(l)
			}
		}
		return issues.ExitReason{}, false
	}
	if info.PID <= 0 {
		return issues.ExitReason{}, false
	}
	var spawned time.Time
	for _, s := range slices.Backward(plog.Spawns) {
		if s.Name == info.Name && s.PID == info.PID {
			spawned = s.At
			break
		}
	}
	if spawned.IsZero() {
		return issues.ExitReason{}, false
	}
	for _, l := range slices.Backward(plog.Exits) {
		if l.Name != info.Name || l.At.After(spawned) {
			continue
		}
		for _, s := range plog.Spawns {
			if s.Name == info.Name && s.PID != info.PID && s.At.After(l.At) && !s.At.After(spawned) {
				return issues.ExitReason{}, false // another run began after it
			}
		}
		return reason(l)
	}
	return issues.ExitReason{}, false
}

// Overview builds the dashboard view from the latest handled update.
func (r *Runtime) Overview() OverviewView {
	r.mu.Lock()
	in := overviewInput{
		now:        time.Now(),
		snap:       r.last.Snapshot,
		inv:        r.inv,
		changes:    r.changes,
		watched:    r.watch.watched,
		version:    r.version,
		configPath: r.d.ConfigPath,
		err:        r.connErr,

		failedPolls: r.failedPolls,
		usage:       r.usage,
	}
	if in.configPath == "" {
		in.configPath = r.configPathOf(r.prefs)
	}
	pidFile, tracker, fsys := r.d.PidFile, r.tracker, r.d.Files()
	r.mu.Unlock()
	in.host = r.hostView()

	if pidFile != "" {
		if fi, err := fsys.Stat(pidFile); err == nil {
			in.uptime = in.now.Sub(fi.ModTime())
		}
	}
	if tracker != nil {
		in.open = tracker.Open()
	}
	return buildOverview(in)
}

func (r *Runtime) emitOverview() { r.opts.Emit(EventOverview, r.Overview()) }

// clearAlerts resolves every open issue and marks every notification read.
func (r *Runtime) clearAlerts() error {
	r.mu.Lock()
	tracker := r.tracker
	r.mu.Unlock()
	if tracker != nil {
		var ids []string
		for _, is := range tracker.Open() {
			ids = append(ids, is.ID)
		}
		if _, err := tracker.ResolveMany(ids); err != nil {
			return err
		}
	}
	err := r.inbox.MarkAllRead()
	r.emitNotifications()
	r.emitOverview()
	return err
}

// actionConn is what a user action needs.
type actionConn struct {
	ctx     context.Context
	client  *supervisor.Client
	mon     *monitor.Monitor
	tracker *issues.Tracker // nil when the issue store could not open
}

// conn returns what an action needs, or why there is no connection.
func (r *Runtime) conn() (actionConn, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch {
	case r.connErr != nil:
		return actionConn{}, r.connErr
	case r.client == nil:
		return actionConn{}, errors.New("not connected to supervisord yet: try again in a moment")
	}
	return actionConn{r.ctx, r.client, r.mon, r.tracker}, nil
}

// errReconnecting replaces the bare "context canceled" of a call cut short
// because its connection was rebuilt (Reconnect or a settings change).
var errReconnecting = errors.New("reconnecting to supervisord: try again in a moment")

// reconnecting maps err to errReconnecting when the connection it ran on
// (conn, the context from Runtime.conn) has ended.
func reconnecting(conn context.Context, err error) error {
	if err != nil && conn.Err() != nil {
		return errReconnecting
	}
	return err
}

// actionGrace is how long after a user action ends the changes it caused
// are still the user's: two polls, at least minActionGrace (or e's own
// minimum, e.g. minRestartGrace).
func (r *Runtime) actionGrace(e expectation) time.Duration {
	r.mu.Lock()
	interval := r.prefs.PollInterval
	if r.mon != nil {
		interval = r.mon.Interval()
	}
	r.mu.Unlock()
	return max(2*interval, minActionGrace, e.minGrace)
}

// act runs a user action against supervisord, then pokes the monitor so
// the frontend sees the result straight away (even when the action failed
// part-way). What the action is expected to change is the user's doing
// (no unexpected exit, crash loop or unreachable issue) from the start of
// the action until actionGrace after it ends.
func (r *Runtime) act(e expectation, do func(ctx context.Context, c *supervisor.Client) error) error {
	if err := r.CheckAction(); err != nil {
		return err
	}
	return r.call(e, do)
}

// call is act without the Read only check, for calls that change nothing
// (reading supervisord's log, rereading the config to compare).
func (r *Runtime) call(e expectation, do func(ctx context.Context, c *supervisor.Client) error) error {
	ac, err := r.conn()
	if err != nil {
		return err
	}
	grace := r.actionGrace(e)
	settle := e.register(ac.tracker, time.Now().Add(actionTimeout+grace))
	done := r.recordAct(e, grace)
	defer done()
	ctx, cancel := context.WithTimeout(ac.ctx, actionTimeout)
	defer cancel()
	err = reconnecting(ac.ctx, do(ctx, ac.client))
	switch {
	case err != nil && e.daemon:
		// supervisord refused or never got the call: an outage from now
		// on is not the user's doing.
		settle(time.Time{})
	default:
		settle(time.Now().Add(grace))
	}
	ac.mon.Poke()
	return err
}

// expectation is what a user action is about to change: processes that
// match, or the daemon itself (and with it every process). The zero value
// changes no process state (e.g. clearing logs).
type expectation struct {
	match func(process string) bool
	// reapplied matches processes of groups being re-added with new
	// settings (Tracker.ExpectApply); nil for other actions.
	reapplied func(process string) bool
	daemon    bool
	// untilReachable holds a daemon expectation while supervisord is down.
	untilReachable bool
	// minGrace raises actionGrace for slow actions.
	minGrace time.Duration
}

// expectProcess covers one process as supervisord names it: "group:name",
// "group:*" (the whole group), or a bare "name" (a process whose group has
// the same name).
func expectProcess(name string) expectation {
	group, proc, ok := strings.Cut(name, ":")
	switch {
	case !ok:
		full := name + ":" + name
		return expectation{match: func(p string) bool { return p == full }}
	case proc == "*":
		return expectGroups(group)
	}
	return expectation{match: func(p string) bool { return p == name }}
}

// expectGroups covers every process in the groups.
func expectGroups(groups ...string) expectation {
	return expectation{match: func(p string) bool {
		g, _, _ := strings.Cut(p, ":")
		return slices.Contains(groups, g)
	}}
}

// expectAll covers every process.
func expectAll() expectation {
	return expectation{match: func(string) bool { return true }}
}

// expectDaemonRestart covers a supervisord restart until actionGrace (at
// least minRestartGrace) after the call: a restart that has not come back
// by then is an outage.
func expectDaemonRestart() expectation {
	return expectation{daemon: true, minGrace: minRestartGrace}
}

// expectDaemonShutdown covers a supervisord shutdown for as long as it
// stays down: the user chose that outage.
func expectDaemonShutdown() expectation {
	return expectation{daemon: true, untilReachable: true}
}

// register hands e to the tracker until until and returns a func that
// moves the deadline.
func (e expectation) register(t *issues.Tracker, until time.Time) func(time.Time) {
	switch {
	case t == nil:
		return func(time.Time) {}
	case e.daemon:
		return t.ExpectDaemon(until, e.untilReachable)
	case e.match != nil:
		return t.ExpectApply(e.match, e.reapplied, until)
	}
	return func(time.Time) {}
}

// groupsInFile lists the process groups defined in an include file.
func (r *Runtime) groupsInFile(path string) ([]string, error) {
	r.mu.Lock()
	d := r.d
	r.mu.Unlock()
	inv, err := config.LoadInventory(d)
	if err != nil {
		return nil, err
	}
	for _, f := range inv.Files {
		if f.Path != path {
			continue
		}
		var groups []string
		seen := map[string]bool{}
		for _, p := range f.Programs {
			if !seen[p.Group] {
				seen[p.Group] = true
				groups = append(groups, p.Group)
			}
		}
		return groups, nil
	}
	return nil, fmt.Errorf("%s is not one of supervisord's config files: check the [include] files= setting", path)
}

// markAllLoaded records every include file, and every file supervisord
// had loaded before (including ones since deleted), as what supervisord
// now runs: after a daemon restart, or after applying every change.
func (r *Runtime) markAllLoaded() error {
	r.mu.Lock()
	d, watcher, old, removed := r.d, r.watcher, r.inv, slices.Clone(r.changes.Removed)
	r.mu.Unlock()
	if watcher == nil {
		return nil
	}
	inv, err := config.LoadInventory(d)
	if err != nil {
		return err
	}
	paths := removed
	for _, f := range append(old.Files, inv.Files...) {
		paths = append(paths, f.Path)
	}
	return r.markLoaded(paths)
}

// loadedSnapshot is the content Visor believes supervisord runs for path.
func (r *Runtime) loadedSnapshot(path string) ([]byte, bool) {
	r.mu.Lock()
	w := r.watcher
	r.mu.Unlock()
	if w == nil {
		return nil, false
	}
	return w.Loaded(path)
}

func (r *Runtime) issueStore() (*issues.Store, *issues.Tracker, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.store == nil {
		if r.storeErr != nil {
			return nil, nil, r.storeErr
		}
		return nil, nil, errors.New("issue history is not open yet: try again in a moment")
	}
	return r.store, r.tracker, nil
}

// watchStore persists per-config Watch toggles in stateDir/watch.json.
// Configs are watched unless turned off.
type watchStore struct {
	path string

	mu  sync.Mutex
	off map[string]bool
}

type watchFile struct {
	Version int             `json:"version"`
	Files   map[string]bool `json:"files"` // path -> watched
}

func newWatchStore(stateDir string) *watchStore {
	w := &watchStore{path: filepath.Join(stateDir, "watch.json"), off: map[string]bool{}}
	if b, err := os.ReadFile(w.path); err == nil {
		var f watchFile
		if json.Unmarshal(b, &f) == nil && f.Version == 1 {
			for p, on := range f.Files {
				if !on {
					w.off[p] = true
				}
			}
		}
	}
	return w
}

func (w *watchStore) watched(path string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return !w.off[path]
}

func (w *watchStore) set(path string, on bool) error {
	if path == "" {
		return errors.New("choose a config file to watch")
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	wasOff := w.off[path]
	if on {
		delete(w.off, path)
	} else {
		w.off[path] = true
	}
	if err := w.persist(); err != nil {
		if wasOff { // keep memory in step with the file
			w.off[path] = true
		} else {
			delete(w.off, path)
		}
		return err
	}
	return nil
}

// persist writes watch.json atomically. Caller holds mu.
func (w *watchStore) persist() error {
	f := watchFile{Version: 1, Files: map[string]bool{}}
	for p := range w.off {
		f.Files[p] = false
	}
	b, err := json.Marshal(f)
	if err != nil {
		return err
	}
	dir := filepath.Dir(w.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("save watch settings: %w", err)
	}
	tmp, err := os.CreateTemp(dir, "watch-*.tmp")
	if err != nil {
		return fmt.Errorf("save watch settings: %w", err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(b); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("save watch settings: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("save watch settings: %w", err)
	}
	if err := os.Rename(tmp.Name(), w.path); err != nil {
		return fmt.Errorf("save watch settings: %w", err)
	}
	return nil
}
