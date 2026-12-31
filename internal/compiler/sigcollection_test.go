package compiler

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/rugaroo-ruby/rugaroo/internal/rbs"
)

// The bundled collection types an installed gem of the signatures' major.minor version, unless the gem ships a sig/ or
// the program's own collection has it (decision 651).
func TestBundledCollection(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for _, name := range []string{"same/3.2/a.rbs", "same/3.10/a.rbs", "other/2.9/a.rbs", "ships/1.0/a.rbs", "mine/1.0/a.rbs"} {
		f, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		class := map[byte]string{'s': "Same", 'o': "Other", 'm': "Mine"}[name[0]]
		if name == "ships/1.0/a.rbs" {
			class = "Ships"
		}
		_, err = f.Write([]byte("class " + class + "\n  def v" + filepath.Ext(filepath.Dir(name))[1:] + ": () -> String\nend\n"))
		if err != nil {
			t.Fatal(err)
		}
	}
	err := w.Close()
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	c := &Compiler{sigs: map[string]*rbs.ClassDecl{}, gemSigs: fstest.MapFS{"sig/collection.zip": {Data: buf.Bytes()}}}
	for _, gem := range []string{"same-3.2.7", "other-2.10.0", "ships-1.0.1", "mine-1.0.1"} {
		lib := filepath.Join(root, "gems", gem, "lib")
		err = os.MkdirAll(lib, 0o750)
		if err != nil {
			t.Fatal(err)
		}
		c.gemDirs = append(c.gemDirs, lib)
	}
	err = os.Mkdir(filepath.Join(root, "gems", "ships-1.0.1", "sig"), 0o750)
	if err != nil {
		t.Fatal(err)
	}
	c.loadBundledCollection(map[string]bool{"mine": true})
	if len(c.sigs) != 1 || c.sigs["Same"] == nil || len(c.sigs["Same"].Methods) != 1 || c.sigs["Same"].Methods[0].Name != "v2" {
		t.Errorf("loaded %v, want same 3.2's alone", c.sigs)
	}
}
