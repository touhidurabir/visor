package admin

import "runtime"

// functions are what the scripts share. owner is the user the folders must
// belong to: root, or the tester in tests.
var functions = statFunction(runtime.GOOS) + `
# root_only PATH OWNER: PATH and all above it are OWNER's or root's, closed
# to others, and no symlink.
root_only() {
	case $1 in
	/*) ;;
	*) return 1 ;;
	esac
	case $1 in
	*//*|*/../*|*/..|*/./*|*/.) return 1 ;;
	esac
	ro_path=$1
	while :; do
		[ -L "$ro_path" ] && return 1
		ro_stat=$(owner_mode "$ro_path") || return 1
		case ${ro_stat%% *} in
		0|"$2") ;;
		*) return 1 ;;
		esac
		case ${ro_stat##* } in
		*[2367][0-7]|*[2367]) return 1 ;;
		esac
		[ "$ro_path" = / ] && return 0
		ro_path=${ro_path%/*}
		[ -n "$ro_path" ] || ro_path=/
	done
}

# same PID STARTED OWNER: the process is still the supervisord that was shown.
same() {
	set -- "$1" "$2" "$3" $(ps -o lstart= -p "$1")
	[ $# -gt 3 ] || return 1
	sm_pid=$1 sm_started=$2 sm_owner=$3
	shift 3
	[ "$*" = "$sm_started" ] || return 1
	set -- $(ps -o uid= -p "$sm_pid")
	[ "${1:-}" = "$sm_owner" ] || return 1
	case $(ps -ww -o command= -p "$sm_pid") in
	*supervisord*) return 0 ;;
	esac
	return 1
}

# its_socket PATH OWNER: PATH is a socket of OWNER's, and no symlink.
its_socket() {
	[ -S "$1" ] && [ ! -L "$1" ] || return 1
	is_stat=$(owner_mode "$1") || return 1
	[ "${is_stat%% *}" = "$2" ]
}

# call SOCKET SECONDS METHOD: one XML-RPC call without parameters. What the
# other side answers is only ever a hint: the process list decides.
call() {
	curl -q -sS --noproxy '*' --max-time "$2" --unix-socket "$1" -H 'Content-Type: text/xml' \
		--data "<?xml version=\"1.0\"?><methodCall><methodName>$3</methodName></methodCall>" http://localhost/RPC2
}
`

// statFunction is owner_mode PATH: "uid mode" of PATH itself.
func statFunction(goos string) string {
	if goos == "darwin" {
		return "owner_mode() { stat -f '%u %Lp' -- \"$1\"; }\n"
	}
	return "owner_mode() { stat -c '%u %a' -- \"$1\"; }\n"
}

// allowed are the programs a script may run, per OS. Everything else in a
// script is a shell built-in or one of the functions above.
var allowed = map[string][]string{
	"darwin": {"launchctl", "curl", "ps", "stat", "rm", "grep", "sleep"},
	"linux": {"apt-get", "apt-cache", "systemctl", "supervisorctl", "ps", "stat", "rm", "grep", "sleep",
		"base64", "cat", "chmod", "chown", "ln", "mktemp", "mv", "sed", "sha256sum"},
}
