package boot

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func findEnv(t *testing.T, src string) (*Manifest, []Unstable) {
	t.Helper()
	dir := writeEntry(t, "entry.rb", src)
	m, err := Capture(context.Background(), filepath.Join(dir, "entry.rb"))
	if err != nil {
		t.Fatal(err)
	}
	us, err := m.FindUnstable(context.Background(), func(string, string) []string { return []string{"x"} }, func(string) bool { return true }, nil)
	if err != nil {
		t.Fatal(err)
	}
	return m, us
}

// marked are the methods whose local v us names, each with the variables it is said to come from.
func marked(m *Manifest, us []Unstable) map[string]string {
	out := map[string]string{}
	for _, u := range us {
		if u.Kind == UnstableCapture && u.Name == "v" {
			names := make([]string, len(u.Env))
			for i, e := range u.Env {
				names[i] = e.Name
			}
			out[m.DefineMethods[u.Index].Name] = strings.Join(names, " ")
		}
	}
	return out
}

func fixedNames(us []Unstable) []string {
	var out []string
	for _, u := range us {
		if u.Kind == UnstableFixed {
			out = append(out, u.Name)
		}
	}
	return out
}

const envMacro = "class K\n  def self.set(n, v)\n    define_method(n) { v }\n  end\n"

// A value made from the environment is found, set or not, however it was derived, and by its line where both boots agree.
func TestFindUnstableEnv(t *testing.T) {
	needRuby(t)
	t.Setenv("FAKE_KEY", "build-time-fake")
	t.Setenv("FAKE_COUNT", "7")
	m, us := findEnv(t, envMacro+`
  local = ENV["FAKE_KEY"].reverse
  set :derived, local
  set :count, Integer(ENV.fetch("FAKE_COUNT")) * 2
  other = Integer(ENV.fetch("FAKE_UNSET", 5))
  set :unset, other
  set :same, ENV["FAKE_KEY"] == "production"
  set :home, ENV["HOME"]
  set :fixed, "fixed"
  @text = ENV["FAKE_KEY"]
end
`)
	want := map[string]string{"derived": "", "count": "FAKE_COUNT", "unset": "FAKE_UNSET", "same": "FAKE_KEY", "home": "HOME"}
	got := marked(m, us)
	for name, env := range want {
		if e, ok := got[name]; !ok || e != env {
			t.Errorf("%s: found %v, from %q, want %q", name, ok, e, env)
		}
	}
	if len(got) != len(want) {
		t.Errorf("found %d values, want %d", len(got), len(want))
	}
	for _, s := range m.ClassState {
		if s.Owner == "K" && s.Desc != "String" {
			t.Error("the manifest holds the text of a class's ivar")
		}
	}
}

// Where the load phase does not run with another value, that variable stays, the others are still judged, and what holds
// its text is found by it.
func TestFindUnstableEnvFixed(t *testing.T) {
	needRuby(t)
	t.Setenv("FAKE_LEVEL", "info")
	t.Setenv("FAKE_KEY", "build-time-fake")
	m, us := findEnv(t, envMacro+`
  level = ENV["FAKE_LEVEL"]
  raise ArgumentError, "no level #{level}" unless %w[info debug].include?(level)
  set :level, level
  key = ENV["FAKE_KEY"]
  set :key, key
end
`)
	if got := fixedNames(us); !slices.Equal(got, []string{"FAKE_LEVEL"}) {
		t.Errorf("fixed: %q", got)
	}
	if got := marked(m, us); got["key"] != "FAKE_KEY" || got["level"] != "FAKE_LEVEL" {
		t.Errorf("found %v", got)
	}
}

// The variable a load phase failed on is the one it read last, when its error does not say; a default is no name.
func TestFindUnstableEnvLast(t *testing.T) {
	needRuby(t)
	t.Setenv("FAKE_KEY", "build-time-fake")
	m, us := findEnv(t, envMacro+`
  raise "no" if ENV["FAKE_ONE"]
  raise "no" unless %w[a b].include?(ENV.fetch("FAKE_TWO", "a"))
  key = ENV.fetch("FAKE_OTHER", ENV["FAKE_KEY"])
  set :key, key
end
`)
	if got := fixedNames(us); !slices.Equal(got, []string{"FAKE_ONE", "FAKE_TWO"}) {
		t.Errorf("fixed: %q", got)
	}
	if marked(m, us)["key"] == "" {
		t.Error("key is not found")
	}
	for _, r := range m.EnvReads {
		if !strings.HasPrefix(r.Name, "FAKE_") && !keptEnv(r.Name) {
			t.Error("a value was recorded as a variable's name")
		}
	}
}

// A variable that starts something when it is set does not hang the build, and is not set for the program's own switches.
func TestFindUnstableEnvHang(t *testing.T) {
	needRuby(t)
	defer func(d time.Duration) { changedGrace = d }(changedGrace)
	changedGrace = time.Second
	t.Setenv("FAKE_KEY", "build-time-fake")
	m, us := findEnv(t, envMacro+"  key = ENV['FAKE_KEY']\n  sleep 600 if ENV['FAKE_SERVE']\n  set :key, key\n  set :fixed, 1\nend\n")
	if got := fixedNames(us); !slices.Equal(got, []string{"FAKE_SERVE"}) {
		t.Errorf("fixed: %q", got)
	}
	if got := marked(m, us); got["key"] != "FAKE_KEY" {
		t.Errorf("found %v", got)
	}
	if got := m.envChanges(func(string) bool { return false }, nil); len(got) != 1 || got[0].Name != "FAKE_KEY" {
		t.Errorf("a variable only the program reads, and that is not set, would be changed: %d", len(got))
	}
}

// A boot that a busy machine makes slow is given more time, so that its variables are not taken for ones the load phase
// needs as they are.
func TestFindUnstableEnvSlow(t *testing.T) {
	needRuby(t)
	defer func(d time.Duration) { changedGrace = d }(changedGrace)
	changedGrace = time.Second
	t.Setenv("FAKE_KEY", "build-time-fake")
	once := strconv.Quote(filepath.Join(t.TempDir(), "once"))
	m, us := findEnv(t, envMacro+"  key = ENV['FAKE_KEY']\n  if ENV['FAKE_SLOW'] && !File.exist?("+once+")\n    File.write("+once+", '')\n    sleep 600\n  end\n  set :key, key\nend\n")
	if got := fixedNames(us); len(got) > 0 {
		t.Errorf("fixed: %q", got)
	}
	if got := marked(m, us); got["key"] != "FAKE_KEY" {
		t.Errorf("found %v", got)
	}
}

// What a failed boot printed says a variable's name where Ruby quoted its value.
func TestCaptureErrorHidesEnv(t *testing.T) {
	needRuby(t)
	t.Setenv("FAKE_KEY", "build-time-fake")
	dir := writeEntry(t, "entry.rb", "Integer(ENV['FAKE_KEY'])\n")
	_, err := Capture(context.Background(), filepath.Join(dir, "entry.rb"))
	if err == nil || strings.Contains(err.Error(), os.Getenv("FAKE_KEY")) || !strings.Contains(err.Error(), "$FAKE_KEY") {
		t.Error("the error holds the value, or does not name the variable")
	}
}
