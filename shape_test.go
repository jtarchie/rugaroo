package rugaroo

import (
	"bytes"
	"cmp"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
)

// shapeFile records what each example's Go looks like, so a change that keeps the output but makes the program bigger or less typed fails (decision 621).
const shapeFile = "testdata/shape.tsv"

var updateShapes = flag.Bool("update", false, "record the examples' shapes in testdata/shape.tsv, and what TestStripped finds in testdata/stripped.tsv")

// shape is what decision 621 holds an example's generated Go to.
type shape struct {
	lines int // of main.go; may grow by shapeGrowth
	dyn   int // call sites of a generated dispatcher: calls on an untyped receiver
	every int // every-name switches (rbSendByName, rbResponds_byName): a computed send the compiler could not bound
}

const shapeHeader = "example\tlines\tdyn_calls\tevery_name\n"

var (
	dynCallSite = regexp.MustCompile(`\brbDyn[A-Z]\w*\(rb[FV]?Call\b`)
	everyName   = regexp.MustCompile(`(?m)^func rb(?:SendByName|Responds_byName)\(`)
)

func shapeOf(code []byte) shape {
	return shape{bytes.Count(code, []byte("\n")), len(dynCallSite.FindAllIndex(code, -1)), len(everyName.FindAllIndex(code, -1))}
}

// worse says how got falls short of the recorded shape, "" when it does not. Lines have slack, 5% and 200 for the small programs, as an ordinary prelude edit moves them; the counts have none.
func (s shape) worse(got shape) string {
	var out []string
	if limit := s.lines + s.lines/20 + 200; got.lines > limit {
		out = append(out, fmt.Sprintf("%d lines of Go, recorded %d (limit %d)", got.lines, s.lines, limit))
	}
	if got.dyn > s.dyn {
		out = append(out, fmt.Sprintf("%d dynamic calls, recorded %d", got.dyn, s.dyn))
	}
	if got.every > s.every {
		out = append(out, fmt.Sprintf("%d every-name switches, recorded %d", got.every, s.every))
	}
	return strings.Join(out, "; ")
}

func parseShapes(data string) (map[string]shape, error) {
	shapes := map[string]shape{}
	for line := range strings.Lines(strings.TrimPrefix(data, shapeHeader)) {
		var name string
		var s shape
		_, err := fmt.Sscanf(line, "%s\t%d\t%d\t%d", &name, &s.lines, &s.dyn, &s.every)
		if err != nil {
			return nil, fmt.Errorf("%s: %q: %w", shapeFile, line, err)
		}
		shapes[name] = s
	}
	return shapes, nil
}

var recordedShapes = sync.OnceValues(func() (map[string]shape, error) {
	data, err := os.ReadFile(shapeFile)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("recorded shapes: %w", err)
	}
	return parseShapes(string(data))
})

var (
	shapeMu   sync.Mutex
	newShapes = map[string]shape{}
)

// shapeLane reports whether this run generates the Go the baseline was recorded from: another lane (RUGAROO_INT_OVERFLOW, RUGAROO_COMPILER, ...) generates other Go. The harness's own variables change none.
func shapeLane() bool {
	return !slices.ContainsFunc(os.Environ(), func(kv string) bool {
		return strings.HasPrefix(kv, "RUGAROO_") && !strings.HasPrefix(kv, "RUGAROO_TEST_") && !strings.HasPrefix(kv, "RUGAROO_NO_MRI_CACHE=")
	})
}

// checkShape holds an example's generated Go to its recorded shape, or notes it under -update.
func checkShape(t *testing.T, name string, code []byte) {
	t.Helper()
	if !shapeLane() {
		return
	}
	got := shapeOf(code)
	if *updateShapes {
		shapeMu.Lock()
		defer shapeMu.Unlock()
		newShapes[name] = got
		return
	}
	recorded, err := recordedShapes()
	if err != nil {
		t.Fatal(err)
	}
	want, ok := recorded[name]
	const record = "go test -run TestExamples . -update"
	if !ok {
		t.Errorf("no recorded shape; record it with `%s`", record)
		return
	}
	if w := want.worse(got); w != "" {
		t.Errorf("the generated Go got worse (decision 621): %s\nfix the typing, or if the growth is meant, record it with `%s` and say why in the commit", w, record)
	}
}

// writeShapes merges the shapes this run saw into the file, so -run may name one example; rows whose example is gone are dropped.
func writeShapes(t *testing.T) {
	t.Helper()
	recorded, err := recordedShapes()
	if err != nil {
		t.Fatal(err)
	}
	shapes := maps.Clone(recorded)
	maps.Copy(shapes, newShapes)
	maps.DeleteFunc(shapes, func(name string, _ shape) bool {
		_, serr := os.Stat(filepath.Join("examples", name, "main.rb"))
		return errors.Is(serr, fs.ErrNotExist)
	})
	var out strings.Builder
	out.WriteString(shapeHeader)
	for _, name := range slices.SortedFunc(maps.Keys(shapes), cmp.Compare[string]) {
		s := shapes[name]
		fmt.Fprintf(&out, "%s\t%d\t%d\t%d\n", name, s.lines, s.dyn, s.every)
	}
	err = os.WriteFile(shapeFile, []byte(out.String()), 0o600)
	if err != nil {
		t.Fatal(err)
	}
}

func TestShape(t *testing.T) {
	t.Parallel()
	slot(t)
	got := shapeOf([]byte("package main\nfunc rbSendByName(recv any) any {\n\treturn rbDynFoo(how, recv)\n}\nfunc rbDynFoo(how int) any {\n\trbDynBar(rbCall, x)\n\treturn rbDynOp_plus(rbFCall, x)\n}\n"))
	want := shape{lines: 8, dyn: 2, every: 1}
	if got != want {
		t.Errorf("shapeOf = %+v, want %+v", got, want)
	}
	base := shape{lines: 10000, dyn: 3, every: 0}
	for _, c := range []struct {
		got  shape
		fail bool
	}{
		{base, false},
		{shape{10700, 3, 0}, false},
		{shape{10701, 3, 0}, true},
		{shape{10000, 4, 0}, true},
		{shape{10000, 3, 1}, true},
		{shape{9000, 0, 0}, false},
	} {
		if w := base.worse(c.got); (w != "") != c.fail {
			t.Errorf("worse(%+v) = %q, want a failure: %v", c.got, w, c.fail)
		}
	}
	shapes, err := parseShapes(shapeHeader + "001_x\t10\t2\t1\n")
	if err != nil || shapes["001_x"] != (shape{10, 2, 1}) {
		t.Errorf("parseShapes = %v, %v", shapes, err)
	}
	_, err = parseShapes("001_x\tten\t2\t1\n")
	if err == nil {
		t.Error("a malformed row parses")
	}
}
