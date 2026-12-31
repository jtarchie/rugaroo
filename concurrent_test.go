package rugaroo

import (
	"fmt"
	"os"
	"os/exec"
	"sync"
	"testing"
)

// concurrentSrc reaches the type graph's local flow, tuple joins, an untyped receiver's dispatcher, a mutable String and
// a binary one; n makes each program its own, so no cache or memo answers it.
const concurrentSrc = `
class Shape%[1]d
  attr_reader :name

  def initialize(name) = @name = name
  def area(scale) = scale > 1 ? [scale, "big"] : [%[1]d, "small"]
end

class Log%[1]d
  def initialize = @out = String.new
  def add(text) = (@out << text; self)
  def to_s = @out
end

def pick(flag)
  found = flag ? 1 : "one"
  found = nil if flag == :none
  found
end

log = Log%[1]d.new
shapes = [Shape%[1]d.new("a"), Shape%[1]d.new("b")]
shapes.each_with_index do |s, i|
  size, word = s.area(i)
  if size > %[1]d
    log.add(s.name).add(word)
  else
    log.add(word)
  end
end
counts = shapes.map(&:name).tally
puts log, counts, pick(true), pick(:none).inspect
puts "\u00e9".b.length
puts format("%%05d", %[1]d), "a-b"[/(\w)-(\w)/, 2]
`

// TestConcurrentCompile compiles several programs at once in one process, as cmd/rubyspec -j does. Built with -race it
// fails on a package variable a compile writes (#161); without, only on what Go itself catches (a concurrent map write).
func TestConcurrentCompile(t *testing.T) {
	t.Setenv("RUGAROO_NO_INFER_CACHE", "1") // nor the output cache: each compile runs every pass
	t.Setenv("RUGAROO_NO_OUTPUT_CACHE", "1")
	var wg sync.WaitGroup
	for i := range 4 {
		wg.Go(func() {
			name := fmt.Sprintf("concurrent%d.rb", i)
			_, _, err := Compile(t.Context(), name, fmt.Appendf(nil, concurrentSrc, i))
			if err != nil {
				t.Errorf("%s: %v", name, err)
			}
		})
	}
	wg.Wait()
}

// TestConcurrentCompileRace runs TestConcurrentCompile in a test binary built with -race.
func TestConcurrentCompileRace(t *testing.T) {
	if !deepLane {
		t.Skip("builds the compiler again with -race: -tags deep")
	}
	cmd := exec.CommandContext(t.Context(), "go", "test", "-race", "-count=1", "-run", "^TestConcurrentCompile$", ".")
	cmd.Env = os.Environ()
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}
