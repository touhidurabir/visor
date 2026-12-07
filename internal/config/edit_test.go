package config

import (
	"errors"
	"os"
	"strings"
	"testing"
)

const debian = `; supervisor config file

[unix_http_server]
file=/var/run/supervisor.sock   ; (the path to the socket file)
chmod=0700                       ; sockef file mode (default 0700)

[supervisord]
logfile=/var/log/supervisor/supervisord.log
`

const fedora = `
[unix_http_server]
file=/run/supervisor/supervisor.sock   ; (the path to the socket file)
;chmod=0700                 ; sockef file mode (default 0700)
;chown=nobody:nogroup       ; socket file uid:gid owner

[supervisord]
`

func TestOpenSocketAddsOneLine(t *testing.T) {
	brew, err := os.ReadFile("testdata/homebrew.conf")
	if err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{"Homebrew": string(brew), "Debian": debian, "Fedora": fedora, "CRLF": strings.ReplaceAll(debian, "\n", "\r\n"), "no end of line": "[unix_http_server]"} {
		next, err := OpenSocket([]byte(content), 501, "penny")
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		eol := "\n"
		if name == "CRLF" {
			eol = "\r\n"
		}
		// Taking the line away again gives the file byte for byte.
		if got := strings.Replace(string(next), "chown=penny"+eol, "", 1); got != content && got != content+eol {
			t.Errorf("%s: more than one line changed:\n%s", name, next)
		}
		f, err := ParseINI(strings.NewReader(string(next)), "x")
		if err != nil {
			t.Fatal(err)
		}
		s, _ := f.Section("unix_http_server")
		if v, _ := s.Get("chown"); v != "penny" {
			t.Errorf("%s: chown = %q", name, v)
		}
		before, _ := ParseINI(strings.NewReader(content), "x")
		was, _ := before.Section("unix_http_server")
		a, _ := was.Get("file")
		if b, _ := s.Get("file"); a != b {
			t.Errorf("%s: file = %q, was %q", name, b, a)
		}
	}
}

func TestOpenSocketReplacesRootsOwn(t *testing.T) {
	for in, want := range map[string]string{
		"[unix_http_server]\nchown=root ; mine\nfile=/s\n":      "[unix_http_server]\nchown=penny ; mine\nfile=/s\n",
		"[unix_http_server]\nfile=/s\n Chown : root:wheel\n":    "",
		"[unix_http_server]\nfile=/s\nChown = root:wheel\n":     "[unix_http_server]\nfile=/s\nChown = penny\n",
		"[unix_http_server]\nfile=/s\nchown=penny\n":            "[unix_http_server]\nfile=/s\nchown=penny\n",
		"[unix_http_server]\nchown=root\n[x]\nchown=root:www\n": "[unix_http_server]\nchown=penny\n[x]\nchown=root:www\n",
	} {
		next, err := OpenSocket([]byte(in), 501, "penny")
		if want == "" {
			if err == nil && strings.Contains(string(next), "chown=penny") {
				continue // an indented line belongs to file=, so the new line is the only chown
			}
			t.Errorf("%q: %v %q", in, err, next)
			continue
		}
		if err != nil || string(next) != want {
			t.Errorf("%q\ngot  %q, %v\nwant %q", in, next, err, want)
		}
	}
}

// A socket that was opened to others on purpose stays as it is.
func TestOpenSocketNotWhenShared(t *testing.T) {
	for _, line := range []string{"chmod=0770", "chmod=0777", "chmod=0701", "chown=root:supervisor", "chown=www", "chown=:staff", "chmod=what"} {
		if _, err := OpenSocket([]byte("[unix_http_server]\nfile=/s\n"+line+"\n"), 501, "penny"); !errors.Is(err, ErrSocketShared) {
			t.Errorf("%s: %v", line, err)
		}
	}
	for _, in := range []string{"[supervisord]\n", "[ unix_http_server ]\nfile=/s\n", "[unix_http_server]\nfile=/s\n[unix_http_server]\nchmod=0700\n", ""} {
		if _, err := OpenSocket([]byte(in), 501, "penny"); !errors.Is(err, ErrNoSocketSection) {
			t.Errorf("%q: %v", in, err)
		}
	}
}

func TestOpenSocketUserNames(t *testing.T) {
	for name, want := range map[string]string{"penny": "penny", "a.b-c_1": "a.b-c_1", `DOM\penny`: "501", "penny rose": "501", "12": "501", "": "501", "x;y": "501", "ü": "501", "-x": "501"} {
		next, err := OpenSocket([]byte("[unix_http_server]\n"), 501, name)
		if err != nil || string(next) != "[unix_http_server]\nchown="+want+"\n" {
			t.Errorf("%q: %q, %v", name, next, err)
		}
	}
}
