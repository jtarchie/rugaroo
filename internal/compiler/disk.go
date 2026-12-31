package compiler

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
)

// disk is how a compile looks at the file system: it keeps what every look saw, so a cached result can be held to the same
// answers later (decision 633). The caches' manifest is this record and not a list of what a compile is thought to read;
// TestDiskIsTheOnlyReader keeps a new read from going around it. A nil disk looks and records nothing.
type disk struct {
	mu  sync.Mutex
	saw map[string]string // diskKey -> diskState
}

// The kinds of look, each a prefix of its absolute path in the manifest. A file read has none: the path alone.
const (
	lookStat = "stat:" // "file", "dir" or "" for nothing there
	lookDir  = "dir:"  // the names in it, a directory's with a slash
	lookLink = "link:" // where the path leads once its symlinks are resolved
)

// bootHook is where a boot's own hook file was: another directory each run, gone after it; what the boot saw is the key's (bootHash).
var bootHook = regexp.MustCompile(`/rugaroo-(?:boot|trace)-[0-9]+/[^/]+$`)

// note records the look at path, the first one: a file that changed under a running compile then matches neither text.
func (d *disk) note(kind, path, state string) {
	if d == nil {
		return
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = path
	}
	if bootHook.MatchString(abs) {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.saw == nil {
		d.saw = map[string]string{}
	}
	if _, ok := d.saw[kind+abs]; !ok {
		d.saw[kind+abs] = state
	}
}

// seen is a copy of the record.
func (d *disk) seen() map[string]string {
	if d == nil {
		return map[string]string{}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	out := maps.Clone(d.saw)
	if out == nil {
		out = map[string]string{}
	}
	return out
}

func (d *disk) readFile(path string) ([]byte, error) {
	data, err := os.ReadFile(path) //nolint:gosec // a file the program or its gems name
	d.note("", path, fileState(data, err))
	return data, err //nolint:wrapcheck // the *PathError names the file; the callers add what it was read for
}

// isFile reports whether path is a file, through symlinks.
func (d *disk) isFile(path string) bool {
	state := statState(path)
	d.note(lookStat, path, state)
	return state == "file"
}

func (d *disk) readDir(path string) ([]os.DirEntry, error) {
	ents, err := os.ReadDir(path)
	d.note(lookDir, path, dirState(ents, err))
	return ents, err //nolint:wrapcheck // as readFile
}

// realPath is realPath with the resolution recorded.
func (d *disk) realPath(path string) string {
	r := realPath(path)
	d.note(lookLink, path, r)
	return r
}

// diskState is what the look key names sees now.
func diskState(key string) string {
	if p, ok := strings.CutPrefix(key, lookStat); ok {
		return statState(p)
	}
	if p, ok := strings.CutPrefix(key, lookDir); ok {
		return dirState(os.ReadDir(p))
	}
	if p, ok := strings.CutPrefix(key, lookLink); ok {
		return resolvePath(p)
	}
	return fileState(os.ReadFile(key)) //nolint:gosec // a file the stored compile read
}

func fileState(data []byte, err error) string {
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func statState(path string) string {
	info, err := os.Stat(path) //nolint:gosec,nolintlint // a path the compile looks at; gosec flags it or not by what else the package holds
	switch {
	case err != nil:
		return ""
	case info.IsDir():
		return "dir"
	}
	return "file"
}

func dirState(ents []os.DirEntry, err error) string {
	if err != nil {
		return ""
	}
	names := make([]string, len(ents))
	for i, e := range ents {
		names[i] = e.Name()
		if e.IsDir() {
			names[i] += "/"
		}
	}
	slices.Sort(names)
	return fileState([]byte(strings.Join(names, "\x00")), nil)
}

// resolvePath is path with its symlinks resolved, itself when nothing is there.
func resolvePath(path string) string {
	r, err := filepath.EvalSymlinks(path)
	if err != nil {
		return path
	}
	return r
}

// walkDir is filepath.WalkDir with each directory's listing recorded, so a file added later is seen.
func (d *disk) walkDir(root string, fn fs.WalkDirFunc) error {
	return filepath.WalkDir(root, func(path string, e fs.DirEntry, err error) error { //nolint:wrapcheck // fn's own errors
		if path == root && err != nil {
			d.note(lookDir, path, "")
		}
		if err == nil && e.IsDir() {
			_, _ = d.readDir(path)
		}
		return fn(path, e, err)
	})
}
