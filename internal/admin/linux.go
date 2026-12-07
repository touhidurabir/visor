package admin

import (
	"encoding/base64"
	"fmt"
	"io/fs"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/touhidurabir/visor/internal/platform"
)

// Linux' operations. Their scripts and everything in them go to the shell
// on standard input, so contents may be part of them.

// frame is the whole input of the shell pkexec runs: its values as quoted
// words, its contents as functions that print them, and the script. The
// shell has read main before main runs, and main gets no input, so no
// command in it can swallow what follows.
func frame(o Op) []byte {
	var b strings.Builder
	b.WriteString("PATH=/usr/sbin:/usr/bin:/sbin:/bin LC_ALL=C.UTF-8 DEBIAN_FRONTEND=noninteractive\nexport PATH LC_ALL DEBIAN_FRONTEND\n")
	for i, f := range o.files {
		// '_' isn't a base64 character, so no line of the content can end it.
		fmt.Fprintf(&b, "file%d() { base64 -d <<'VISOR_%d'\n", i, i)
		s := encode(f)
		for len(s) > 76 {
			b.WriteString(s[:76] + "\n")
			s = s[76:]
		}
		fmt.Fprintf(&b, "%s\nVISOR_%d\n}\n", s, i)
	}
	b.WriteString("set --")
	for _, a := range o.args {
		b.WriteString(" '" + strings.ReplaceAll(a, "'", `'\''`) + "'")
	}
	return []byte(b.String() + "\n" + wrap(o.body))
}

func encode(b []byte) string { return base64.StdEncoding.EncodeToString(b) }

var (
	confForm = regexp.MustCompile(`^/[A-Za-z0-9_./-]+$`)
	ownerArg = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_.-]*|[0-9]+)$`)
)

func unitOK(unit string) bool { return unit == "supervisor" || unit == "supervisord" }

// More codes.
const (
	CodeWrite   = 21 // a file couldn't be written
	CodeInstall = 30 // the package tool failed
	CodeUndone  = 31 // it didn't start with the change; the old file is back and it runs
)

// linuxFunctions are shared by the scripts below.
//
// answers CONF SECONDS waits until supervisord answers. While its programs
// stop it says SHUTDOWN_STATE, and the 30 seconds for coming back start when
// it no longer does.
const linuxFunctions = `
answers() {
	an_waited=0 an_quiet=0
	while :; do
		if an_out=$(supervisorctl -c "$1" pid 2>&1); then return 0; fi
		case $an_out in
		*SHUTDOWN_STATE*)
			an_quiet=0
			an_waited=$((an_waited + 1))
			[ "$an_waited" -le "$2" ] || return 28
			;;
		*)
			an_quiet=$((an_quiet + 1))
			if [ "$an_quiet" -gt 30 ]; then printf '%s\n' "$an_out"; return 27; fi
			;;
		esac
		sleep 1
	done
}

# alive CONF: a supervisord with CONF runs.
alive() { ps -C supervisord -o args= | grep -Fq -- "$1"; }

# put PATH MODE_FROM: standard input becomes PATH, in one step, with the
# owner and mode of MODE_FROM.
put() {
	pt_tmp=$(mktemp "${1%/*}/.visor.XXXXXX") || return 21
	if cat > "$pt_tmp" && [ -s "$pt_tmp" ] && chown --reference="$2" -- "$pt_tmp" && chmod --reference="$2" -- "$pt_tmp" && mv -fT -- "$pt_tmp" "$1"; then return 0; fi
	rm -f -- "$pt_tmp"
	return 21
}
`

// Marks a script prints for Visor and not for the person: the step that
// begins now, and the config before its change, for Visor's backups.
const (
	MarkStep = "VISOR-STEP:"
	MarkOld  = "VISOR-OLD:"
)

// setup: family, conf, unit, user, owner.
//
// A package that is installed but doesn't start with Visor's line keeps its
// own config.
const setup = linuxFunctions + `
family=$1 conf=$2 unit=$3 user=$4 owner=$5
# An earlier install may have left programs, which the package has started by
# now. A reload waits for them, systemctl restart only 90 seconds.
again() {
	if supervisorctl -c "$conf" pid >/dev/null 2>&1 && supervisorctl -c "$conf" reload; then return 0; fi
	systemctl restart "$unit"
}
case $family in
debian)
	if ! apt-cache show supervisor >/dev/null 2>&1; then apt-get update || return 30; fi
	apt-get install -y -o DPkg::Lock::Timeout=60 supervisor || return 30
	;;
*) return 30 ;;
esac
[ -f "$conf" ] && root_only "$conf" "$owner" || return 22
echo VISOR-STEP:1
old=
if ! grep -Eqi '^chown[[:space:]]*[=:]' "$conf" && [ "$(grep -c '^\[unix_http_server\]' "$conf")" = 1 ]; then
	old=$(base64 -w0 "$conf") || return 21
	echo "VISOR-OLD:$old"
	sed "/^\[unix_http_server\]/a chown=$user" "$conf" | put "$conf" "$conf" || return 21
fi
echo VISOR-STEP:2
systemctl enable "$unit" || return 27
again
answers "$conf" 600
code=$?
if [ "$code" = 0 ] || [ "$code" = 28 ]; then return "$code"; fi
if [ -n "$old" ]; then
	printf '%s' "$old" | base64 -d | put "$conf" "$conf" || return 21
	again
	answers "$conf" 600 && return 31
fi
return 27`

// Setup installs supervisord with the distro's package tool, starts it now
// and at every start, and gives its socket to one user.
func Setup(family platform.Family, user string) (Op, error) { return setupIn(family, user, 0, "") }

// SetupConf is the config Debian's package brings.
const SetupConf = "/etc/supervisor/supervisord.conf"

func setupIn(family platform.Family, user string, owner int, conf string) (Op, error) {
	if family != platform.FamilyDebian || !ownerArg.MatchString(user) {
		return Op{}, fmt.Errorf("%w: %q for %q", ErrValue, family, user)
	}
	if conf == "" {
		conf = SetupConf
	}
	return Op{name: "setup", body: setup, args: []string{string(family), conf, "supervisor", user, strconv.Itoa(owner)},
		shown: "sudo apt-get install -y supervisor\n# add under [unix_http_server] in " + SetupConf + "\nchown=" + user + "\nsudo systemctl enable supervisor\nsudo systemctl restart supervisor"}, nil
}

// startUnit: unit, conf, owner.
const startUnit = linuxFunctions + `
unit=$1 conf=$2 owner=$3
[ -f "$conf" ] && root_only "$conf" "$owner" || return 22
alive "$conf" && return 24
systemctl enable --now "$unit" || return 27
answers "$conf" 60`

// StartUnit starts the system's supervisord, now and at every start, when
// none runs with conf already.
func StartUnit(unit, conf string) (Op, error) { return startUnitAs(unit, conf, 0) }

func startUnitAs(unit, conf string, owner int) (Op, error) {
	if !unitOK(unit) || !confForm.MatchString(conf) {
		return Op{}, fmt.Errorf("%w: unit %q, config %q", ErrValue, unit, conf)
	}
	return Op{name: "start-unit", body: startUnit, args: []string{unit, conf, strconv.Itoa(owner)}, shown: "sudo systemctl enable --now " + unit}, nil
}

// changeConf: conf, hash, unit, seconds, owner; file0 is the new content.
//
// supervisorctl reload and not systemctl restart: Debian's unit ends
// supervisord after 90 seconds and leaves its programs running, and a
// reload waits for them.
const changeConf = linuxFunctions + `
conf=$1 hash=$2 unit=$3 seconds=$4 owner=$5
[ -f "$conf" ] && root_only "$conf" "$owner" || return 22
have=$(sha256sum < "$conf") && [ "${have%% *}" = "$hash" ] || return 20
old=$(base64 -w0 "$conf") || return 21
file0 | put "$conf" "$conf" || return 21
echo VISOR-STEP:1
if supervisorctl -c "$conf" reload; then
	answers "$conf" "$seconds"
	code=$?
	if [ "$code" = 0 ] || [ "$code" = 28 ]; then return "$code"; fi
	refused=
else
	refused=1
fi
printf '%s' "$old" | base64 -d | put "$conf" "$conf" || return 21
# One that still runs is left alone: systemctl restart would end it after 90
# seconds and leave its programs behind.
if alive "$conf"; then
	if [ -n "$refused" ]; then return 29; fi
	return 27
fi
systemctl restart "$unit"
answers "$conf" "$seconds" && return 31
return 27`

// ChangeConf puts next in the place of supervisord.conf and has supervisord
// read it, or puts the old one back. hash is the old content's.
func ChangeConf(conf string, next []byte, hash, unit string, stopWait time.Duration) (Op, error) {
	return changeConfAs(conf, next, hash, unit, stopWait, 0)
}

func changeConfAs(conf string, next []byte, hash, unit string, stopWait time.Duration, owner int) (Op, error) {
	if !unitOK(unit) || !confForm.MatchString(conf) || !hashForm.MatchString(hash) || len(next) == 0 || len(next) > MaxFile || stopWait < 0 || stopWait > 24*time.Hour {
		return Op{}, fmt.Errorf("%w: config %q, unit %q", ErrValue, conf, unit)
	}
	return Op{name: "change-conf", body: changeConf, files: [][]byte{next},
		args:  []string{conf, hash, unit, strconv.Itoa(int(stopWait/time.Second) + 60), strconv.Itoa(owner)},
		shown: "sudo supervisorctl -c " + conf + " reload"}, nil
}

// MaxFile is the largest config Visor saves as the administrator.
const MaxFile = 512 << 10

var hashForm = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Change is one file an action changes: new Content for the file that has
// Hash, a new file (Hash ""), or no file any more (Content nil).
type Change struct {
	Path    string
	Content []byte
	Hash    string
	Mode    fs.FileMode // of a new file; 0 means 0644
}

// changeFiles: owner, then per change its kind, path, hash and mode; the
// contents are file0, file1, … in the same order (empty for a removal).
//
// Everything is checked and every new content is on the disk before the
// first file changes.
const changeFiles = `
owner=$1
shift
n=0 count=$(($# / 4))
clean() {
	cl=0
	while [ "$cl" -le "$n" ] || [ "$cl" -lt "$count" ]; do
		eval "cl_tmp=\${tmp$cl:-}"
		[ -z "$cl_tmp" ] || rm -f -- "$cl_tmp"
		cl=$((cl + 1))
	done
}
while [ "$n" -lt "$count" ]; do
	kind=$1 path=$2 hash=$3 mode=$4
	shift 4
	set -- "$@" "$kind" "$path" "$hash" "$mode"
	dir=${path%/*}
	root_only "$dir" "$owner" || { clean; echo "$dir"; return 22; }
	if [ "$kind" = create ]; then
		if [ -e "$path" ] || [ -L "$path" ]; then clean; echo "$path"; return 23; fi
	else
		if [ ! -f "$path" ] || ! root_only "$path" "$owner"; then clean; echo "$path"; return 22; fi
		have=$(sha256sum < "$path") && [ "${have%% *}" = "$hash" ] || { clean; echo "$path"; return 20; }
	fi
	if [ "$kind" != delete ]; then
		tmp=$(mktemp "$dir/.visor.XXXXXX") || { clean; return 21; }
		eval "tmp$n=\$tmp"
		"file$n" > "$tmp" || { clean; return 21; }
		if [ "$kind" = create ]; then
			chmod "$mode" -- "$tmp" || { clean; return 21; }
		else
			chown --reference="$path" -- "$tmp" && chmod --reference="$path" -- "$tmp" || { clean; return 21; }
		fi
	fi
	n=$((n + 1))
done
n=0
while [ "$n" -lt "$count" ]; do
	eval "tmp=\${tmp$n:-}"
	case $1 in
	create) ln -T -- "$tmp" "$2" ;;
	write) mv -fT -- "$tmp" "$2" ;;
	delete) rm -f -- "$2" ;;
	esac || { echo "$2"; clean; return 21; }
	shift 4
	n=$((n + 1))
done
clean
return 0`

// ChangeFiles changes configs only the administrator can write: all of them
// or none.
func ChangeFiles(changes []Change) (Op, error) { return changeFilesAs(changes, 0) }

func changeFilesAs(changes []Change, owner int) (Op, error) {
	if len(changes) == 0 || len(changes) > 200 {
		return Op{}, fmt.Errorf("%w: %d files", ErrValue, len(changes))
	}
	o := Op{name: "change-files", body: changeFiles, args: []string{strconv.Itoa(owner)}}
	seen := map[string]bool{}
	for _, c := range changes {
		if !filepath.IsAbs(c.Path) || filepath.Clean(c.Path) != c.Path || filepath.Dir(c.Path) == "/" || !plain(c.Path) || strings.HasSuffix(c.Path, "/") || seen[c.Path] {
			return Op{}, fmt.Errorf("%w: %q", ErrValue, c.Path)
		}
		seen[c.Path] = true
		kind, mode := "write", c.Mode.Perm()
		switch {
		case len(c.Content) > MaxFile, c.Hash != "" && !hashForm.MatchString(c.Hash), c.Hash == "" && c.Content == nil:
			return Op{}, fmt.Errorf("%w: %q", ErrValue, c.Path)
		case c.Content == nil:
			kind = "delete"
		case c.Hash == "":
			kind = "create"
		}
		if mode == 0 {
			mode = 0o644
		}
		if mode&0o022 != 0 {
			return Op{}, fmt.Errorf("%w: mode %o for %q", ErrValue, mode, c.Path)
		}
		o.args = append(o.args, kind, c.Path, c.Hash, fmt.Sprintf("%04o", mode))
		o.files = append(o.files, c.Content)
		o.shown += map[string]string{"write": "sudoedit ", "create": "sudoedit ", "delete": "sudo rm "}[kind] + quote(c.Path) + "\n"
	}
	o.shown = strings.TrimSpace(o.shown)
	return o, nil
}
