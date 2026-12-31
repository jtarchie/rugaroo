package compiler

import (
	"context"
	"os"
	"strings"
	"testing"
)

// An eager pass (errPruneIncomplete's fallback emits every dispatcher) refuses a mutable String's reader by code D only
// when pruning keeps its dispatcher, as the lazy pass does: minitest's never-called __mt_send_probe notes every name, so
// the eager pass emits the dispatchers of strbuf_test.rb's readers, which nothing reaches (decision 543 §4). Loaded
// beside string_test.rb, whose pruning comes up short, it failed this way (decision 84's suite as one program).
func TestStrDynLateEager(t *testing.T) {
	t.Setenv("RUGAROO_NO_INFER_CACHE", "1")
	src, err := os.ReadFile("../../testdata/test/strbuf_test.rb")
	if err != nil {
		t.Fatal(err)
	}
	opts := options{testEager: true}
	_, err = compile(context.Background(), os.DirFS("../.."), []Source{{Name: "strbuf_test.rb", Src: src}}, &opts)
	if err != nil {
		t.Fatalf("eager compile: %v", err)
	}
}

// An eager pass still refuses a wrapper kept code reaches: testdata/errors/strbuf.txtar's dispatcher cases fail the
// same way with every dispatcher emitted up front.
func TestStrDynLateEagerKept(t *testing.T) {
	t.Setenv("RUGAROO_NO_INFER_CACHE", "1")
	ar, err := os.ReadFile("../../testdata/errors/strbuf.txtar")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"strbuf_dispatcher.rb", "strbuf_ivar_reader_dynamic.rb"} {
		t.Run(name, func(t *testing.T) {
			_, src, ok := strings.Cut(string(ar), "-- "+name+" --\n")
			if !ok {
				t.Fatalf("no %s in strbuf.txtar", name)
			}
			src, _, _ = strings.Cut(src, "\n-- ")
			opts := options{testEager: true}
			_, err := compile(context.Background(), os.DirFS("../.."), []Source{{Name: "main.rb", Src: []byte(src + "\n")}}, &opts)
			if err != nil || !strings.Contains(strings.Join(opts.warnings, "\n"), "decision 619") {
				t.Fatalf("err = %v, warnings %q: want the refusal's fallback (decision 619)", err, opts.warnings)
			}
		})
	}
}

// A deferred refusal whose marker survives pruning is raised; one pruned away is not.
func TestStrDynLateCheck(t *testing.T) {
	t.Parallel()
	c := &Compiler{}
	kept := c.strDynLateBody(compileError{msg: "kept"})
	c.strDynLateBody(compileError{msg: "pruned"})
	defer func() {
		ce, ok := recover().(compileError)
		if !ok || ce.msg != "kept" {
			t.Fatalf("recovered %v, want the kept refusal", ce)
		}
	}()
	c.strDynLateCheck([]byte("func DynTag() any {\n" + kept + "}\n"))
	t.Fatal("no refusal")
}
