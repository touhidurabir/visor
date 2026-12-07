# Visor bridge. Sent over SSH and run for the length of one connection; it is
# never written to disk on the server. It relays connections to supervisord's
# socket and reads files, so a user who reaches supervisord only through sudo
# runs sudo once per connection instead of once per call.
#
# Works with Python 2.7 and 3.6+. Frames on stdin/stdout:
#   type (1 byte) | id (uint32 BE) | length (uint32 BE) | payload
# From Visor: O open (payload "unix:<path>" or "tcp:<host>:<port>"),
#   D data, X close, R read file, T tail file (json {path, max}),
#   S stat, G glob, P ping, W replace (json {path, data (base64), hash}),
#   C create (json {path, data}), U delete (json {path, hash}),
#   A check (json {path, what: write|remove|folder}), L user exists,
#   M usage (json {pids}), Y start supervisord's service (json {conf}: the
#   config a running one would have), K create one folder (its path).
# To Visor: H hello (json), o opened, D data, X closed, r file, t tail,
#   s stat (json), g glob (json list), p pong, w/c/u/a/k done, l (json bool),
#   y service (json {unit, state, journal}; unit "" when systemd has none),
#   m usage (json {hz, page, cores, mem, pids: {pid: [cpu ticks, rss pages, procs]}}),
#   e error (json {errno, code, msg}; code ECHANGED: the file is no longer
#   what Visor read).
import base64
import errno
import glob
import hashlib
import json
import os
import select
import socket
import stat
import struct
import subprocess
import sys
import tempfile
import time

MAX_READ = 32 << 20
HEADER = struct.Struct(">cII")


def b(s):
    if isinstance(s, bytes):
        return s
    return s.encode("utf-8")


def text(p):
    return p.decode("utf-8")


def write_all(data):
    while data:
        n = os.write(1, data)
        data = data[n:]


def send(kind, ident, payload=b""):
    payload = b(payload)
    write_all(HEADER.pack(b(kind), ident, len(payload)) + payload)


class Changed(Exception):
    """The file is no longer what Visor read, so it is left alone."""


def message(e):
    try:
        return str(e)
    except Exception:  # Python 2: a unicode message that isn't ASCII
        return repr(e)


def send_error(ident, e):
    if isinstance(e, Changed):
        send("e", ident, json.dumps({"errno": 0, "code": "ECHANGED", "msg": message(e)}))
        return
    code = getattr(e, "errno", None) or 0
    msg = getattr(e, "strerror", None) or message(e)
    send("e", ident, json.dumps({"errno": code, "code": errno.errorcode.get(code, ""), "msg": msg}))


def name_of(fn, ident):
    try:
        return fn(ident)[0]
    except (KeyError, ImportError):
        return str(ident)


def user_name(uid):
    try:
        import pwd
        return name_of(pwd.getpwuid, uid)
    except ImportError:
        return str(uid)


def group_name(gid):
    try:
        import grp
        return name_of(grp.getgrgid, gid)
    except ImportError:
        return str(gid)


def stat_json(path):
    st = os.stat(path)
    return json.dumps({
        "mode": st.st_mode,
        "size": st.st_size,
        "mtime": st.st_mtime,
        "uid": st.st_uid,
        "gid": st.st_gid,
        "dev": st.st_dev,
        "ino": st.st_ino,
        "owner": user_name(st.st_uid),
        "group": group_name(st.st_gid),
    })


def read_file(path):
    f = open(path, "rb")
    try:
        data = f.read(MAX_READ + 1)
    finally:
        f.close()
    if len(data) > MAX_READ:
        raise IOError(errno.EFBIG, "file too large")
    return data


def tail_file(path, most):
    f = open(path, "rb")
    try:
        f.seek(0, 2)
        size = f.tell()
        start = max(0, size - most)
        f.seek(start)
        return f.read(most)
    finally:
        f.close()


def sha(data):
    return hashlib.sha256(data).hexdigest()


def write_fd(fd, data):
    while data:
        n = os.write(fd, data)
        data = data[n:]
    os.fsync(fd)


def sync_dir(d):
    try:
        fd = os.open(d, os.O_RDONLY)
    except OSError:
        return
    try:
        os.fsync(fd)
    except OSError:
        pass
    os.close(fd)


def temp_beside(path):
    # Hidden, so an include glob such as conf.d/* doesn't pick it up.
    return tempfile.mkstemp(prefix="." + os.path.basename(path) + ".visor-",
                            suffix=".tmp", dir=os.path.dirname(path))


def unlink_quietly(name):
    if name:
        try:
            os.unlink(name)
        except OSError:
            pass


def replace_file(path, data, want):
    # The file a symlink points at is written; the link stays.
    target = os.path.realpath(path)
    try:
        st = os.stat(target)
    except OSError as e:
        if e.errno == errno.ENOENT:
            raise Changed(path + " was deleted")
        raise
    if not stat.S_ISREG(st.st_mode):
        raise ValueError(path + " is not a regular file")
    if sha(read_file(target)) != want:
        raise Changed(path)
    fd, tmp = temp_beside(target)
    try:
        try:
            os.fchmod(fd, stat.S_IMODE(st.st_mode))
            if os.getuid() == 0:  # as root (sudo), keep the owner too
                os.fchown(fd, st.st_uid, st.st_gid)
            else:  # keep the group, where this user may set it
                try:
                    os.fchown(fd, -1, st.st_gid)
                except OSError:
                    pass
            write_fd(fd, data)
        finally:
            os.close(fd)
        # Last look: an edit made meanwhile still wins.
        if sha(read_file(target)) != want:
            raise Changed(path)
        os.rename(tmp, target)
        tmp = None
    finally:
        unlink_quietly(tmp)
    sync_dir(os.path.dirname(target))


def create_file(path, data, mode):
    if os.path.lexists(path):
        raise OSError(errno.EEXIST, "file exists")
    fd, tmp = temp_beside(path)
    try:
        try:
            os.fchmod(fd, (mode or 0o644) & 0o777)
            write_fd(fd, data)
        finally:
            os.close(fd)
        try:
            # A hard link fails if a file appeared meanwhile; rename wouldn't.
            os.link(tmp, path)
        except OSError as e:
            if e.errno in (errno.EEXIST, errno.EACCES, errno.EPERM):
                raise
            if os.path.lexists(path):  # no hard links here: check, then rename
                raise OSError(errno.EEXIST, "file exists")
            os.rename(tmp, path)
            tmp = None
    finally:
        unlink_quietly(tmp)
    sync_dir(os.path.dirname(path))


def delete_file(path, want):
    if sha(read_file(path)) != want:
        raise Changed(path)
    os.unlink(path)  # a symlink itself
    sync_dir(os.path.dirname(path))


def check(path, what):
    wx = os.W_OK | os.X_OK
    if what == "write":
        target = os.path.realpath(path)
        os.stat(target)
        ok = os.access(target, os.W_OK) and os.access(os.path.dirname(target), wx)
    elif what == "remove":
        if not os.path.lexists(path):
            raise OSError(errno.ENOENT, "no such file or directory")
        ok = os.access(os.path.dirname(path), wx)
    elif what == "folder":
        os.stat(path)
        ok = os.access(path, wx)
    else:
        raise ValueError("unknown check " + what)
    if not ok:
        raise OSError(errno.EACCES, "permission denied")


def user_exists(name):
    import pwd
    try:
        if name.isdigit():
            pwd.getpwuid(int(name))
        else:
            pwd.getpwnam(name)
        return True
    except KeyError:
        return False


def open_conn(spec):
    spec = text(spec)
    if spec.startswith("unix:"):
        s = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        s.connect(spec[5:])
        return s
    if spec.startswith("tcp:"):
        host, port = spec[4:].rsplit(":", 1)
        return socket.create_connection((host, int(port)), 10)
    raise ValueError("unknown address " + spec)


def usage(pids):
    # Each pid's process tree from /proc, in one pass: CPU ticks (utime,
    # stime and the reaped children's cutime, cstime), resident pages and
    # how many processes. Without /proc (or with hidepid) it answers less.
    root = os.environ.get("VISOR_BRIDGE_PROC", "/proc")
    out = {"hz": os.sysconf("SC_CLK_TCK"), "page": os.sysconf("SC_PAGE_SIZE"), "pids": {}}
    # The machine's size: online cores, and MemTotal (kB) from meminfo.
    # Online cores ignore CPU affinity, unlike Go's runtime.NumCPU here.
    out["cores"] = 0
    out["mem"] = 0
    try:
        out["cores"] = os.sysconf("SC_NPROCESSORS_ONLN")
    except (ValueError, OSError):
        pass
    try:
        with open(os.path.join(root, "meminfo"), "rb") as f:
            for line in f.read().decode("ascii", "replace").splitlines():
                if line.startswith("MemTotal:"):
                    out["mem"] = int(line.split()[1]) * 1024
                    break
    except (IOError, OSError, ValueError, IndexError):
        pass
    if not pids:
        return out
    try:
        names = os.listdir(root)
    except OSError:
        return out
    procs = {}
    kids = {}
    for n in names:
        if not n.isdigit():
            continue
        try:
            with open(os.path.join(root, n, "stat"), "rb") as f:
                line = f.read().decode("utf-8", "replace")
        except (IOError, OSError):
            continue
        # Fields after the command's last ")": rest[k] is field k + 3.
        rest = line[line.rfind(")") + 1:].split()
        if len(rest) < 22:
            continue
        try:
            ppid = int(rest[1])
            ticks = sum(int(x) for x in rest[11:15])
            rss = max(int(rest[21]), 0)
        except ValueError:
            continue
        procs[int(n)] = (ticks, rss)
        kids.setdefault(ppid, []).append(int(n))
    for pid in pids:
        if pid not in procs:
            continue
        ticks = rss = count = 0
        seen = set()
        stack = [pid]
        while stack:
            p = stack.pop()
            if p in seen or p not in procs:
                continue
            seen.add(p)
            ticks += procs[p][0]
            rss += procs[p][1]
            count += 1
            stack.extend(kids.get(p, []))
        out["pids"][str(pid)] = [ticks, rss, count]
    return out


def running_with(conf):
    # A supervisord with this config is alive, though its socket may be gone:
    # a second one would run every program twice.
    root = os.environ.get("VISOR_BRIDGE_PROC", "/proc")
    try:
        names = os.listdir(root)
    except OSError:
        return False
    for n in names:
        if not n.isdigit():
            continue
        try:
            with open(os.path.join(root, n, "cmdline"), "rb") as f:
                args = f.read().decode("utf-8", "replace").split("\0")
        except (IOError, OSError):
            continue
        if not any(os.path.basename(a) in ("supervisord", "supervisor.supervisord") for a in args[:4]):
            continue
        try:
            cwd = os.readlink(os.path.join(root, n, "cwd"))
        except (IOError, OSError):
            cwd = "/"
        if os.path.realpath(os.path.join(cwd, config_of(args))) == os.path.realpath(conf):
            return True
    return False


def config_of(args):
    # supervisord's -c, also as -nc, -c<path> and --configuration=<path>.
    # Without one it takes the distro's.
    for i, a in enumerate(args):
        if a.startswith("--configuration="):
            return a.split("=", 1)[1]
        short = a[1:].split("c", 1)
        if a == "--configuration" or (a.startswith("-") and not a.startswith("--") and len(short) == 2 and not short[0].strip("nstkvh")):
            return short[1] if a != "--configuration" and short[1] else (args[i + 1:] + [""])[0]
    for p in ("/etc/supervisord.conf", "/etc/supervisor/supervisord.conf"):
        if os.path.exists(p):
            return p
    return ""


def tool(name):
    # Tests only, and never as root.
    d = os.environ.get("VISOR_BRIDGE_BIN") if os.geteuid() != 0 else None
    for d in [d] if d else ["/usr/bin", "/bin"]:
        p = os.path.join(d, name)
        if os.access(p, os.X_OK):
            return p
    return None


def start_service(conf):
    # Yields a command to run or seconds to wait, gets (code, output) back,
    # and ends by yielding the answer: main keeps serving meanwhile. Visor
    # sends no command and no name: there are two, and systemd knows which.
    systemctl, journalctl = tool("systemctl"), tool("journalctl")
    out = {"unit": "", "state": "", "journal": []}
    if running_with(conf):
        out["state"] = "running"
        yield out
        return
    if systemctl is None:
        yield out
        return
    for unit in ("supervisor", "supervisord"):
        code, _ = yield [systemctl, "cat", "--no-pager", unit]
        if code == 0:
            out["unit"] = unit
            break
    else:
        yield out
        return
    # Only what it says from here on: an earlier run's error isn't this one's.
    since = "@%d" % (time.time() - 1)
    code, said = yield [systemctl, "is-active", out["unit"]]
    if code != 0:
        code, said = yield [systemctl, "--no-ask-password", "start", out["unit"]]
        if code != 0:
            out["journal"] = said.splitlines()[-20:]
        yield 2.0  # it may end straight after it started
    _, said = yield [systemctl, "is-active", out["unit"]]
    out["state"] = said.strip()[:40]
    if journalctl is not None:
        code, said = yield [journalctl, "-u", out["unit"], "--since", since, "-n", "20", "--no-pager", "-o", "cat"]
        if code == 0:
            out["journal"] += said.splitlines()[-20:]
    out["journal"] = [l[:500] for l in out["journal"][-40:]]
    yield out


class Job(object):
    """A start_service on its way, one command at a time, without a thread."""

    def __init__(self, ident, conf):
        self.ident = ident
        self.steps = start_service(conf)
        self.proc = None
        self.out = None
        self.until = 0
        self.end = time.time() + 60
        self.take(next(self.steps))

    def take(self, what):
        self.proc = None
        if isinstance(what, dict):
            send("y", self.ident, json.dumps(what))
            self.steps = None
        elif isinstance(what, float):
            self.until = time.time() + what
        else:
            self.out = tempfile.TemporaryFile()
            null = open(os.devnull, "rb")
            try:
                self.proc = subprocess.Popen(what, stdin=null, stdout=self.out, stderr=subprocess.STDOUT, close_fds=True)
            finally:
                null.close()

    def tend(self):
        # Returns False when it is done.
        try:
            if self.proc is None:
                if time.time() >= self.until:
                    self.take(self.steps.send(None))
            elif self.proc.poll() is not None:
                self.out.seek(0)
                said = self.out.read(1 << 20).decode("utf-8", "replace")
                self.out.close()
                self.take(self.steps.send((self.proc.returncode, said)))
            elif time.time() > self.end:
                raise IOError(errno.ETIMEDOUT, "systemctl didn't finish within 60 seconds. It goes on on the server")
        except Exception as e:
            send_error(self.ident, e)
            self.steps = None
        return self.steps is not None


def make_dir(path):
    # One folder, where the one above it exists and no part is a symlink. As
    # root, only where nobody else can write on the way: they could swap a
    # folder for a link between a look and the mkdir.
    if not os.path.isabs(path) or path.startswith("//") or os.path.normpath(path) != path or "\0" in path:
        raise ValueError("not a plain path: " + path)
    part = os.path.dirname(path)
    while True:
        st = os.lstat(part)
        if not stat.S_ISDIR(st.st_mode):
            raise ValueError(part + " is a link or not a folder")
        if os.geteuid() == 0 and (st.st_uid != 0 or st.st_mode & 0o022):
            raise ValueError("root doesn't create a folder below " + part + ", because another user can write there")
        if part == "/":
            break
        part = os.path.dirname(part)
    old = os.umask(0o022)
    try:
        os.mkdir(path, 0o755)  # refuses anything that is there
    finally:
        os.umask(old)


def hello():
    info = {"v": 1, "uid": os.getuid(), "user": user_name(os.getuid()),
            "python": sys.version.split()[0]}
    try:
        info["groups"] = [group_name(g) for g in os.getgroups()]
    except OSError:
        info["groups"] = []
    send("H", 0, json.dumps(info))


def main():
    conns = {}
    socks = {}
    jobs = []
    buf = b""
    hello()
    while True:
        jobs = [j for j in jobs if j.tend()]
        try:
            ready, _, _ = select.select([0] + list(conns.values()), [], [], 0.2 if jobs else None)
        except select.error as e:
            if e.args[0] == errno.EINTR:
                continue
            raise
        for r in ready:
            if r == 0:
                chunk = os.read(0, 65536)
                if not chunk:
                    return
                buf += chunk
                continue
            ident = socks[r]
            try:
                data = r.recv(65536)
            except socket.error:
                data = b""
            if data:
                send("D", ident, data)
            else:
                r.close()
                del conns[ident]
                del socks[r]
                send("X", ident)
        while len(buf) >= HEADER.size:
            kind, ident, n = HEADER.unpack(buf[:HEADER.size])
            if len(buf) < HEADER.size + n:
                break
            payload = buf[HEADER.size:HEADER.size + n]
            buf = buf[HEADER.size + n:]
            handle(kind, ident, payload, conns, socks, jobs)


def handle(kind, ident, payload, conns, socks, jobs):
    try:
        if kind == b"O":
            s = open_conn(payload)
            conns[ident] = s
            socks[s] = ident
            send("o", ident)
        elif kind == b"D":
            s = conns.get(ident)
            if s is not None:
                try:
                    s.sendall(payload)
                except socket.error:
                    pass
        elif kind == b"X":
            s = conns.pop(ident, None)
            if s is not None:
                del socks[s]
                s.close()
        elif kind == b"R":
            send("r", ident, read_file(text(payload)))
        elif kind == b"T":
            req = json.loads(text(payload))
            send("t", ident, tail_file(req["path"], int(req["max"])))
        elif kind == b"S":
            send("s", ident, stat_json(text(payload)))
        elif kind == b"G":
            send("g", ident, json.dumps(sorted(glob.glob(text(payload)))))
        elif kind == b"P":
            send("p", ident)
        elif kind == b"W":
            req = json.loads(text(payload))
            replace_file(req["path"], base64.b64decode(req.get("data") or ""), req["hash"])
            send("w", ident)
        elif kind == b"C":
            req = json.loads(text(payload))
            create_file(req["path"], base64.b64decode(req.get("data") or ""), req.get("mode") or 0)
            send("c", ident)
        elif kind == b"U":
            req = json.loads(text(payload))
            delete_file(req["path"], req["hash"])
            send("u", ident)
        elif kind == b"A":
            req = json.loads(text(payload))
            check(req["path"], req["what"])
            send("a", ident)
        elif kind == b"M":
            req = json.loads(text(payload))
            send("m", ident, json.dumps(usage([int(p) for p in req.get("pids") or []])))
        elif kind == b"Y":
            job = Job(ident, json.loads(text(payload))["conf"])
            if job.steps is not None:
                jobs.append(job)
        elif kind == b"K":
            make_dir(text(payload))
            send("k", ident)
        elif kind == b"L":
            send("l", ident, json.dumps(user_exists(text(payload).strip())))
        else:
            raise ValueError("unknown frame")
    except Exception as e:  # report every failure to Visor, keep serving
        send_error(ident, e)


main()
