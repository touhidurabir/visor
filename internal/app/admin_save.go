package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"github.com/touhidurabir/visor/internal/admin"
	"github.com/touhidurabir/visor/internal/apply"
	"github.com/touhidurabir/visor/internal/doctor"
	"github.com/touhidurabir/visor/internal/fix"
	"github.com/touhidurabir/visor/internal/platform"
)

// Saving configs only the administrator can write (a Linux package's
// /etc/supervisor/conf.d). The folder stays protected: the system asks for
// a password each time, once per action. Only services made for Visor's own
// window do this (newTab). An AI tool's never ask.

var (
	// ErrAskedInVain: the password window gave no go-ahead. Nothing changed.
	ErrAskedInVain = errors.New("nothing was changed")
	// ErrCheckRefused: supervisord's parser says no before anybody is asked.
	ErrCheckRefused = errors.New("supervisord would refuse this config")
)

// adminSaver is how this computer saves as the administrator.
type adminSaver struct {
	// do asks for the administrator once and makes all changes or none.
	do       func([]admin.Change) (admin.Result, error)
	canAsk   func() bool
	rootOnly func(path string) error
	// check asks supervisord's parser about the setup with changed files.
	check func(conf string, changed map[string][]byte) (out string, refused bool)

	mu      sync.Mutex
	refused string // what the parser refused last: the same again is saved anyway
}

func realAdminSaver() *adminSaver {
	h := realFixHost()
	find := testFind(doctor.FindIn(platform.LoginPATH))
	do := func(changes []admin.Change) (admin.Result, error) {
		op, err := admin.ChangeFiles(changes)
		if err != nil {
			return admin.Result{}, err
		}
		return h.admin.Run(context.Background(), op, func(string) {})
	}
	return &adminSaver{do: do, canAsk: h.canAsk, rootOnly: h.rootOnly, check: func(conf string, changed map[string][]byte) (string, bool) {
		bin, _, err := find()
		if err != nil {
			return "", false
		}
		out, ok, ran := fix.CheckWith(context.Background(), bin, conf, "/", changed, fix.ServiceEnv()...) // the system's service works in /
		return out, ran && !ok
	}}
}

// may reports whether path can be changed or created as the administrator:
// it and every folder above it are root's alone, and it is no symlink. So is
// supervisord.conf: whoever can change that chooses the folder.
func (a *adminSaver) may(conf, path string) bool {
	if a == nil || !a.canAsk() || a.rootOnly(conf) != nil || a.rootOnly(filepath.Dir(path)) != nil {
		return false
	}
	fi, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return true
	}
	return err == nil && fi.Mode().IsRegular() && a.rootOnly(path) == nil
}

// checkFirst asks supervisord's parser before anybody types a password,
// because taking back a refused config needs a second one. The parser sees
// a copy of the setup and can be wrong, so the same change a second time
// goes through.
func (a *adminSaver) checkFirst(conf string, changed map[string][]byte) error {
	h := sha256.New()
	paths := make([]string, 0, len(changed))
	for p := range changed {
		paths = append(paths, p)
	}
	slices.Sort(paths)
	for _, p := range paths {
		_, _ = fmt.Fprintf(h, "%s\n%d\n%s\n", p, len(changed[p]), changed[p])
	}
	key := hex.EncodeToString(h.Sum(nil))
	a.mu.Lock()
	again := a.refused == key
	a.refused = ""
	a.mu.Unlock()
	if again {
		return nil
	}
	out, refused := a.check(conf, changed)
	if !refused {
		return nil
	}
	a.mu.Lock()
	a.refused = key
	a.mu.Unlock()
	e := fix.Explain(fix.Failure{Fix: fix.Start, ConfigCheck: out, Facts: fix.Facts{Config: conf}})
	return fmt.Errorf("%w. %s Nothing was saved yet. The check can be wrong: do it again to save it anyway", ErrCheckRefused, e.Why)
}

// change is do with its outcome in words.
func (a *adminSaver) change(changes ...admin.Change) error {
	for _, c := range changes {
		if len(c.Content) > admin.MaxFile {
			return fmt.Errorf("%w: %s is larger than %d KB, too large to save as the administrator", apply.ErrNotWritable, filepath.Base(c.Path), admin.MaxFile>>10)
		}
	}
	res, err := a.do(changes)
	switch {
	case errors.Is(err, admin.ErrValue):
		return fmt.Errorf("%w: %v", apply.ErrNotWritable, err)
	case errors.Is(err, admin.ErrDismissed):
		return fmt.Errorf("%w: the password window was closed", ErrAskedInVain)
	case errors.Is(err, admin.ErrNotAllowed):
		return fmt.Errorf("%w: the password wasn't accepted", ErrAskedInVain)
	case errors.Is(err, admin.ErrNoWindow):
		return fmt.Errorf("%w: your desktop has no password window that Visor can ask with, so change the file in a terminal", ErrAskedInVain)
	case err != nil:
		return fmt.Errorf("%w (%v)", apply.ErrUnknownOutcome, err)
	}
	switch res.Code {
	case 0:
		return nil
	case admin.CodeChanged:
		return fmt.Errorf("%s: %w", res.Output, apply.ErrChangedOnDisk)
	case admin.CodeExists:
		return fmt.Errorf("%s: %w", res.Output, apply.ErrExists)
	case admin.CodeUnsafe:
		return fmt.Errorf("%w: somebody other than the administrator can change %s, or it is a link", apply.ErrNotWritable, res.Output)
	}
	return fmt.Errorf("%w: the administrator's script ended with code %d: %s", apply.ErrNotWritable, res.Code, res.Output)
}

// adminDisk is this computer's disk, with the administrator for what this
// user can't write.
type adminDisk struct {
	apply.Disk
	a    *adminSaver
	conf string // supervisord.conf
}

// asksFor reports whether changing path needs the administrator, and can
// have them.
func (d adminDisk) asksFor(path string) bool {
	if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
		return !platform.DirWritable(filepath.Dir(path)) && d.a.may(d.conf, path)
	}
	return (d.Disk.CheckWritable(path) != nil || d.Disk.CheckRemovable(path) != nil) && d.a.may(d.conf, path)
}

func (d adminDisk) CheckWritable(path string) error {
	err := d.Disk.CheckWritable(path)
	if err != nil && d.a.may(d.conf, path) {
		return nil
	}
	return err
}

func (d adminDisk) CheckRemovable(path string) error {
	err := d.Disk.CheckRemovable(path)
	if err != nil && d.a.may(d.conf, path) {
		return nil
	}
	return err
}

func (d adminDisk) Replace(path string, content []byte, expectedHash string) error {
	if !d.asksFor(path) {
		return d.Disk.Replace(path, content, expectedHash)
	}
	return d.a.change(admin.Change{Path: path, Content: some(content), Hash: expectedHash})
}

func (d adminDisk) Create(path string, content []byte, perm fs.FileMode) error {
	if !d.asksFor(path) {
		return d.Disk.Create(path, content, perm)
	}
	return d.a.change(admin.Change{Path: path, Content: some(content), Mode: perm})
}

func (d adminDisk) Delete(path, expectedHash string) error {
	if !d.asksFor(path) {
		return d.Disk.Delete(path, expectedHash)
	}
	return d.a.change(admin.Change{Path: path, Hash: expectedHash})
}

// some is content that is there, even when it is empty.
func some(b []byte) []byte {
	if b == nil {
		return []byte{}
	}
	return b
}

// uiDisk is the disk for actions from Visor's own window.
func (r *Runtime) uiDisk() apply.Disk {
	if r.saver == nil {
		return r.disk()
	}
	return adminDisk{apply.Local, r.saver, r.confPath()}
}

// asksFor reports whether d asks for the administrator to change path.
func asksFor(d apply.Disk, path string) bool {
	ad, ok := d.(adminDisk)
	return ok && ad.asksFor(path)
}

// confPath is supervisord.conf.
func (r *Runtime) confPath() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.d.ConfigPath
}

// importAsAdmin writes a whole import with one password, and returns the
// result of each file. When supervisord refuses the files after all, they
// are taken out again, also with one.
func (s *ConfigService) importAsAdmin(dir string, items []ImportItem) ([]ImportResultView, error) {
	out := make([]ImportResultView, len(items))
	changed := map[string][]byte{}
	var changes []admin.Change
	for i, it := range items {
		path := filepath.Join(dir, it.FileName)
		out[i] = ImportResultView{FileName: it.FileName, Path: path}
		if err := s.rt.checkNotMain(path); err != nil {
			return nil, err
		}
		changed[path] = some([]byte(it.Content))
		changes = append(changes, admin.Change{Path: path, Content: changed[path], Mode: keptMode(it.Mode)})
	}
	if err := s.rt.saver.checkFirst(s.rt.confPath(), changed); err != nil {
		return nil, err
	}
	if err := s.rt.saver.change(changes...); err != nil {
		return nil, err
	}
	for i := range out {
		out[i].Written = true
		if err := s.rt.watch.set(out[i].Path, true); err != nil {
			out[i].Error = err.Error()
		}
	}
	for i := range out {
		res, err := s.applyWritten(out[i].Path)
		out[i].Result = res
		if refused(err) {
			return s.takeBackImport(out, changes, err), nil
		}
		if err != nil {
			out[i].Error = err.Error()
		}
	}
	return out, nil
}

// takeBackImport removes the files supervisord can't read. It reads all
// configs at once, so it can't say which of several new ones are good.
func (s *ConfigService) takeBackImport(out []ImportResultView, changes []admin.Change, why error) []ImportResultView {
	for i := range changes {
		changes[i].Hash, changes[i].Content = apply.Hash(changes[i].Content), nil
	}
	rerr := s.rt.saver.change(changes...)
	for i := range out {
		if rerr != nil {
			out[i].Error = fmt.Sprintf("%v: %s. Visor couldn’t take the new files out again (%v)", ErrRejected, faultText(why), rerr)
			continue
		}
		out[i].Written = false
		out[i].Error = fmt.Sprintf("%v: %s. Visor took the new files out again", ErrRejected, faultText(why))
	}
	return out
}

// protectedHint tells an AI tool why it can't save here: it never raises a
// password window.
func (r *Runtime) protectedHint(err error, path string) error {
	if errors.Is(err, apply.ErrNotWritable) && r.saver.may(r.confPath(), path) {
		return fmt.Errorf("%w: only an administrator can change it. Ask the person to save it in Visor instead, where the system asks for their password", err)
	}
	return err
}
