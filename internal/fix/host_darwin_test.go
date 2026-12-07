package fix

import "testing"

func TestJobIn(t *testing.T) {
	const out = "system = {\n\tservices = {\n\t\t       0      - \tcom.apple.x\n\t\t    4120      - \thomebrew.mxcl.supervisor\n\t\t     412      - \tcom.apple.y\n\t}\n\tpid = 4120 is here too\n}"
	for pid, want := range map[int]string{4120: "homebrew.mxcl.supervisor", 412: "com.apple.y", 41: ""} {
		if got := jobIn(out, pid); got != want {
			t.Errorf("%d: %q", pid, got)
		}
	}
}
