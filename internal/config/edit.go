package config

import (
	"bytes"
	"errors"
	"regexp"
	"strconv"
	"strings"
)

var (
	// ErrSocketShared: the config already gives the socket to others. That
	// was done on purpose and isn't changed.
	ErrSocketShared = errors.New("supervisord.conf already opens the socket to others")
	// ErrNoSocketSection: there is no one [unix_http_server] to change.
	ErrNoSocketSection = errors.New("supervisord.conf has no single [unix_http_server] section")
)

var (
	chownKey = regexp.MustCompile(`^([Cc][Hh][Oo][Ww][Nn][ \t]*[=:][ \t]*)([^ \t;]*)(.*)$`)
	plainUsr = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]*$`)
)

// OpenSocket returns a supervisord.conf whose socket belongs to one user:
// one chown= line in [unix_http_server], new or in place of root's. Every
// other byte stays. A name that could be read as something else is written
// as the user's number.
func OpenSocket(content []byte, uid int, name string) ([]byte, error) {
	if !plainUsr.MatchString(name) {
		name = strconv.Itoa(uid)
	}
	lines := bytes.SplitAfter(content, []byte("\n"))
	header, chown, in := -1, -1, false
	for i, l := range lines {
		s := strings.TrimRight(string(l), "\r\n")
		switch t := strings.TrimSpace(s); {
		case t == "" || t[0] == ';' || t[0] == '#' || s[0] == ' ' || s[0] == '\t':
			continue
		case t[0] == '[':
			in = strings.TrimSpace(stripInlineComment(t)) == "[unix_http_server]"
			if in && header >= 0 {
				return nil, ErrNoSocketSection
			}
			if in {
				header = i
			}
		case in && chownKey.MatchString(s):
			chown = i
		}
	}
	if header < 0 {
		return nil, ErrNoSocketSection
	}
	f, err := ParseINI(bytes.NewReader(content), "supervisord.conf")
	if err != nil {
		return nil, err
	}
	s, _ := f.Section("unix_http_server")
	if v, ok := s.Get("chmod"); ok && strings.TrimSpace(v) != "" {
		if mode, err := strconv.ParseUint(strings.TrimSpace(v), 8, 32); err != nil || mode&0o077 != 0 {
			return nil, ErrSocketShared
		}
	}
	owner, group, _ := strings.Cut(strings.TrimSpace(chownOf(s)), ":")
	switch {
	case owner == name && group == "":
		return content, nil
	case owner != "" && owner != "root" && owner != "0", group != "" && group != "root" && group != "wheel" && group != "0":
		return nil, ErrSocketShared
	}

	if chown >= 0 {
		l := string(lines[chown])
		body := strings.TrimRight(l, "\r\n")
		lines[chown] = []byte(chownKey.ReplaceAllString(body, "${1}"+name+"${3}") + l[len(body):])
		return bytes.Join(lines, nil), nil
	}
	head := string(lines[header])
	eol := head[len(strings.TrimRight(head, "\r\n")):]
	if eol == "" { // the header is the file's last line
		eol = "\n"
		lines[header] = []byte(head + eol)
	}
	lines[header] = append(bytes.Clone(lines[header]), []byte("chown="+name+eol)...)
	return bytes.Join(lines, nil), nil
}

func chownOf(s Section) string { v, _ := s.Get("chown"); return v }
