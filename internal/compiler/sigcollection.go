package compiler

import (
	"archive/zip"
	"bytes"
	"io/fs"
	"path"
	"path/filepath"
	"strings"
)

// loadBundledCollection reads the signatures ruby/gem_rbs_collection has for the program's gems from sig/collection.zip
// (decision 651): only those written for the installed gem's major.minor version, as another's may type methods it does
// not have, and none for a gem that ships its own sig/ or that the program's own collection covers (installed).
func (c *Compiler) loadBundledCollection(installed map[string]bool) {
	if c.gemSigs == nil {
		return
	}
	var bundle *zip.Reader
	seen := map[string]bool{}
	for _, lib := range c.gemDirs {
		m := gemLibDir.FindStringSubmatch(filepath.ToSlash(lib))
		if m == nil || seen[m[1]] || installed[m[1]] {
			continue
		}
		seen[m[1]] = true
		_, noSig := c.disk.readDir(filepath.Join(filepath.Dir(lib), "sig"))
		if noSig == nil {
			continue
		}
		if bundle == nil {
			data, err := fs.ReadFile(c.gemSigs, "sig/collection.zip")
			if err != nil {
				return // a test's signatures: no collection
			}
			bundle, err = zip.NewReader(bytes.NewReader(data), int64(len(data)))
			if err != nil {
				c.errorf(nil, nil, "sig/collection.zip: %v", err)
			}
		}
		if v := collectedVersion(bundle, m[1], m[2]); v != "" {
			c.loadCollected(bundle, path.Join(m[1], v))
		}
	}
}

// collectedVersion is the directory of gem's signatures for version's major.minor, or "".
func collectedVersion(bundle fs.FS, gem, version string) string {
	vs, err := fs.ReadDir(bundle, gem)
	if err != nil {
		return "" // not in the collection
	}
	best := ""
	for _, v := range vs {
		if v.IsDir() && minorOf(v.Name()) == minorOf(version) && (best == "" || compareVersions(v.Name(), best) > 0) {
			best = v.Name()
		}
	}
	return best
}

// minorOf is a version's first two numbers: "3.2" of "3.2.7" and of "3.2".
func minorOf(v string) string {
	parts := strings.SplitN(v, ".", 3)
	if len(parts) == 1 {
		return v + ".0"
	}
	return parts[0] + "." + parts[1]
}

func (c *Compiler) loadCollected(bundle fs.FS, dir string) {
	err := fs.WalkDir(bundle, dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := fs.ReadFile(bundle, p)
		if err != nil {
			return err //nolint:wrapcheck // names the file
		}
		c.addSigSource("gem_rbs_collection/"+p, string(data), true, false)
		return nil
	})
	if err != nil {
		c.errorf(nil, nil, "sig/collection.zip: %v", err)
	}
}
