package admin

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Target is a supervisord that runs as root, as the person was shown it.
type Target struct {
	PID     int
	Started string // procs.StartTime
	Socket  string // its unix socket
	// Label is its launchd job, "" when it was started by hand.
	Label string
	// StopWait is how long its programs may take to stop, one group after
	// the other.
	StopWait time.Duration
}

// launchDaemons is where launchd's system jobs are.
const launchDaemons = "/Library/LaunchDaemons"

// BrewJob reports whether label is a job Homebrew makes for supervisord.
// Any other was set up by somebody, and is never removed.
func BrewJob(label string) bool {
	return label == "homebrew.mxcl.supervisor" || label == "sh.brew.supervisor"
}

var startedForm = regexp.MustCompile(`^[A-Za-z0-9: ]{10,40}$`)

func (t Target) check() error {
	switch {
	case t.PID <= 1, !startedForm.MatchString(t.Started), !strings.HasPrefix(t.Socket, "/"), !plain(t.Socket):
		return fmt.Errorf("%w: %+v", ErrValue, t)
	case t.StopWait < 0 || t.StopWait > 24*time.Hour:
		return fmt.Errorf("%w: programs that take %s to stop", ErrValue, t.StopWait)
	}
	return nil
}

// seconds is how long a call that waits for every program may take:
// supervisord kills a program itself after its stopwaitsecs.
func (t Target) seconds() string { return strconv.Itoa(int(t.StopWait/time.Second) + 60) }

// takeOver: pid, started, socket, owner, seconds, label, jobs folder.
//
// The programs stop first, through supervisord: launchd gives a job five
// seconds and then kills it, and whatever it ran goes on alone. Only when
// the process list shows no child any more does the job go.
const takeOver = `
pid=$1 started=$2 socket=$3 owner=$4 seconds=$5 label=$6 jobs=$7
same "$pid" "$started" "$owner" || return 24
if [ -n "$label" ]; then
	plist=$jobs/$label.plist
	if [ -e "$plist" ]; then root_only "$plist" "$owner" || return 22; fi
fi
its_socket "$socket" "$owner" || return 26
call "$socket" "$seconds" supervisor.stopAllProcesses || return 25
n=0
while ps -ax -o ppid= | grep -q "^ *$pid\$"; do
	n=$((n + 1))
	if [ "$n" -gt 10 ]; then
		echo "Still running below it:"
		ps -ax -o ppid=,pid=,comm= | grep "^ *$pid "
		return 25
	fi
	sleep 1
done
same "$pid" "$started" "$owner" || return 24
if [ -n "$label" ]; then
	launchctl bootout "system/$label" || echo "launchctl said no"
else
	call "$socket" 30 supervisor.shutdown || return 27
fi
n=0
while same "$pid" "$started" "$owner"; do
	n=$((n + 1))
	[ "$n" -le 30 ] || return 27
	sleep 1
done
if [ -n "$label" ] && [ -e "$plist" ]; then rm -f -- "$plist" || return 27; fi
return 0`

// TakeOver stops root's supervisord and its programs, and keeps it from
// coming back: the person's own takes its place.
func TakeOver(t Target) (Op, error) { return takeOverIn(t, 0, launchDaemons) }

func takeOverIn(t Target, owner int, jobs string) (Op, error) {
	if err := t.check(); err != nil {
		return Op{}, err
	}
	if t.Label != "" && !BrewJob(t.Label) {
		return Op{}, fmt.Errorf("%w: the job %q isn't Homebrew's", ErrValue, t.Label)
	}
	shown := rpc(t.Socket, "supervisor.stopAllProcesses")
	if t.Label != "" {
		shown += "\nsudo launchctl bootout system/" + t.Label + "\nsudo rm " + launchDaemons + "/" + t.Label + ".plist"
	} else {
		shown += "\nsudo kill " + strconv.Itoa(t.PID)
	}
	return Op{
		name: "takeover", prompt: "Visor wants to stop the supervisord that runs as the administrator.", shown: shown, body: takeOver,
		args: []string{strconv.Itoa(t.PID), t.Started, t.Socket, strconv.Itoa(owner), t.seconds(), t.Label, jobs},
	}, nil
}

// rpc is a call to root's socket as a person would type it.
func rpc(socket, method string) string {
	verb := map[string]string{"supervisor.stopAllProcesses": "stop all", "supervisor.restart": "reload"}[method]
	return "sudo supervisorctl -s " + quote("unix://"+socket) + " " + verb
}

var unquoted = regexp.MustCompile(`^[A-Za-z0-9_./:@%+,=-]+$`)

// quote makes s one word of a shell command: paths come from config files,
// and people paste what they are shown.
func quote(s string) string {
	if unquoted.MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// restart: pid, started, socket, owner, seconds.
//
// supervisor.restart stops the programs properly and reads the config
// again, in the same process. While they stop it answers with another state
// than RUNNING, and the time for coming back starts when it no longer
// answers.
const restart = `
pid=$1 started=$2 socket=$3 owner=$4 seconds=$5
same "$pid" "$started" "$owner" || return 24
its_socket "$socket" "$owner" || return 26
call "$socket" 30 supervisor.restart >/dev/null || return 26
waited=0 quiet=0
while :; do
	sleep 1
	waited=$((waited + 1))
	if state=$(call "$socket" 5 supervisor.getState 2>/dev/null); then
		quiet=0
		case $state in
		*RUNNING*) return 0 ;;
		esac
		[ "$waited" -le "$seconds" ] || return 28
	else
		quiet=$((quiet + 1))
		[ "$quiet" -le 30 ] || return 27
	fi
done`

// Restart asks root's supervisord to start again, so it reads its changed
// config.
func Restart(t Target) (Op, error) { return restartAs(t, 0) }

func restartAs(t Target, owner int) (Op, error) {
	if err := t.check(); err != nil {
		return Op{}, err
	}
	return Op{
		name: "restart", prompt: "Visor wants to restart the supervisord that runs as the administrator.", shown: rpc(t.Socket, "supervisor.restart"), body: restart,
		args: []string{strconv.Itoa(t.PID), t.Started, t.Socket, strconv.Itoa(owner), t.seconds()},
	}, nil
}
