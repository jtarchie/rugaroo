package compiler

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// gemPorts are the gems some of whose files rugaroo replaces or adds to, with the versions the changes were written against (decision 608).
// gemports/<gem>/ holds them by their path under the gem's lib/: x.rb takes the file's place, x.append.rb goes after its text.
var gemPorts = map[string]string{"redis-client": "0.31.", "sidekiq": "8.1."}

var gemLibDir = regexp.MustCompile(`/gems/([^/]+?)-(\d[^/]*)/lib$`)

// portedGemDirs puts a directory with the ported files ahead of the installed gems' own, so MRI at boot and the compiler both find those first.
func portedGemDirs(preludeFS fs.FS, dirs []string) ([]string, error) {
	var ported []string
	for _, dir := range dirs {
		m := gemLibDir.FindStringSubmatch(filepath.ToSlash(dir))
		if m == nil || gemPorts[m[1]] == "" {
			continue
		}
		name, version := m[1], m[2]
		if !strings.HasPrefix(version, gemPorts[name]) {
			return nil, fmt.Errorf("rugaroo replaces parts of the %s gem and knows version %sx only; %s is installed", name, gemPorts[name], version)
		}
		lib, err := portGem(preludeFS, dir, name, version)
		if err != nil {
			return nil, fmt.Errorf("porting %s: %w", name, err)
		}
		ported = append(ported, lib)
	}
	return append(ported, dirs...), nil
}

// portGem writes the ported files under the user cache dir, keyed by their content, as <key>/gems/<name>-<version>/lib: a path the gem rules read as that gem's.
func portGem(preludeFS fs.FS, lib, name, version string) (string, error) {
	root := path.Join("gemports", name)
	files := map[string][]byte{}
	err := fs.WalkDir(preludeFS, root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := fs.ReadFile(preludeFS, p)
		if err != nil {
			return err //nolint:wrapcheck // names the file; portedGemDirs adds the gem
		}
		rel := p[len(root)+1:]
		if base, ok := strings.CutSuffix(rel, ".append.rb"); ok {
			rel = base + ".rb"
			own, rerr := os.ReadFile(filepath.Join(lib, filepath.FromSlash(rel))) //nolint:gosec // an installed gem's file
			if rerr != nil {
				return rerr //nolint:wrapcheck // names the file; portedGemDirs adds the gem
			}
			data = slices.Concat(own, []byte("\n"), data)
		}
		files[rel] = data
		return nil
	})
	if err != nil {
		return "", err //nolint:wrapcheck // portedGemDirs adds the gem
	}
	h := sha256.New()
	names := make([]string, 0, len(files))
	for rel := range files {
		names = append(names, rel)
	}
	slices.Sort(names)
	for _, rel := range names {
		_, _ = fmt.Fprintf(h, "%s\x00%d\x00%s", rel, len(files[rel]), files[rel])
	}
	base, err := os.UserCacheDir()
	if err != nil {
		base = os.TempDir()
	}
	dir := filepath.Join(base, "rugaroo", "ported", hex.EncodeToString(h.Sum(nil))[:16], "gems", name+"-"+version, "lib")
	for _, rel := range names {
		err = writeOnce(filepath.Join(dir, filepath.FromSlash(rel)), files[rel])
		if err != nil {
			return "", err
		}
	}
	return dir, nil
}

// writeOnce writes a file whose path names its content, through a rename, so a concurrent compile never reads half of it.
func writeOnce(target string, data []byte) error {
	_, err := os.Stat(target)
	if err == nil {
		return nil
	}
	err = os.MkdirAll(filepath.Dir(target), 0o750)
	if err != nil {
		return err //nolint:wrapcheck // names the path
	}
	tmp, err := os.CreateTemp(filepath.Dir(target), ".tmp-")
	if err != nil {
		return err //nolint:wrapcheck // names the path
	}
	_, err = tmp.Write(data)
	cerr := tmp.Close()
	err = cmp.Or(err, cerr)
	if err == nil {
		err = os.Rename(tmp.Name(), target)
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
	}
	return err //nolint:wrapcheck // names the path
}
