package procs

/*
#include <libproc.h>
#include <sys/proc_info.h>
#include <string.h>

static int cwd_of(int pid, char *out, int n) {
	struct proc_vnodepathinfo vi;
	if (proc_pidinfo(pid, PROC_PIDVNODEPATHINFO, 0, &vi, sizeof vi) != (int)sizeof vi) return -1;
	strlcpy(out, vi.pvi_cdir.vip_path, n);
	return 0;
}
*/
import "C"

// Cwd is the folder a process works in, "" when macOS doesn't say (another
// user's process).
func Cwd(pid int) string {
	var buf [C.MAXPATHLEN]C.char
	if C.cwd_of(C.int(pid), &buf[0], C.MAXPATHLEN) != 0 {
		return ""
	}
	return C.GoString(&buf[0])
}
