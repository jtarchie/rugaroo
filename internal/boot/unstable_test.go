package boot

import (
	"context"
	"encoding/json"
	"path/filepath"
	"regexp"
	"slices"
	"testing"
)

// A second boot finds what Ruby makes anew each run, derived values and dates too, and Mask leaves none of it: two boots
// of one program mask to one manifest (decision 626).
func TestFindUnstable(t *testing.T) {
	needRuby(t)
	dir := writeEntry(t, "entry.rb", `require "date"
class K
  { rand: rand(1 << 60), str: "k-#{rand(1 << 60)}", year: Time.now.year, sec: Time.now.to_i, day: Date.today.to_s, pid: $$,
    list: [rand(1 << 60)], fixed: "f", seeded: Random.new(1).rand(1 << 60) }.each { |n, v| define_method(n) { v } }
  const_set(:TOKEN, rand(1 << 60).to_s)
  const_set(:PLAIN, "p")
  class_eval "def a = #{rand(1 << 30)}\ndef b = 1"
  class_eval "def c = 2"
end
`)
	defs := func(a, b string) []string { return []string{"a"} }
	gem := func(string) bool { return true }
	masked := make([]string, 2)
	for i := range masked {
		m, err := Capture(context.Background(), filepath.Join(dir, "entry.rb"))
		if err != nil {
			t.Fatal(err)
		}
		us, err := m.FindUnstable(context.Background(), defs, gem, nil)
		if err != nil {
			t.Fatal(err)
		}
		m.Branches, m.Lazy = nil, nil
		out := m.Mask(us, func(string, []Unstable) string { return "masked" })
		data, err := json.Marshal(out)
		if err != nil {
			t.Fatal(err)
		}
		masked[i] = regexp.MustCompile(`rugaroo-boot-[0-9]+`).ReplaceAllString(string(data), "") // where the hook itself was
		if i > 0 {
			continue
		}
		got := map[string]string{}
		for _, d := range out.DefinedMethods("K") {
			if cls, ok := IsUnstable(d.Captures["v"]); ok {
				got[d.Name] = cls
			}
		}
		want := map[string]string{"rand": "Integer", "str": "String", "year": "Integer", "sec": "Integer", "day": "String", "pid": "Integer", "list": ""}
		for name, cls := range want {
			if c, ok := got[name]; !ok || c != cls {
				t.Errorf("%s: unstable %v, class %q, want %q", name, ok, c, cls)
			}
		}
		if len(got) != len(want) {
			t.Errorf("unstable: %v, want only %v", got, want)
		}
		var srcs []string
		for _, e := range out.Evals {
			if e.Self == "K" { // not RubyGems' own gemspecs
				srcs = append(srcs, e.Source)
			}
		}
		if want := []string{"TOKEN = " + UnstableLit("") + "\n", "PLAIN = \"p\"\n", "masked", "def c = 2"}; !slices.Equal(srcs, want) {
			t.Errorf("evals %q", srcs)
		}
	}
	if masked[0] != masked[1] {
		t.Error("two boots of one program mask to different manifests")
	}
}
