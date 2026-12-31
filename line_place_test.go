package rugaroo

import (
	"strings"
	"testing"
)

// A spec copy's //line directives used to print inside main, so a backtrace named the prelude line for the caller.
func TestLineDirectivesStayInTheirFunction(t *testing.T) {
	t.Parallel()
	slot(t)
	out, _, err := Compile(t.Context(), "main.rb", []byte("p [1, 2].tally\n"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "//line main.rb:1\n\tKernel_P(") {
		t.Errorf("main's call is not directly under its //line directive")
	}
	_, main, _ := strings.Cut(string(out), "\nfunc main() {")
	main, _, _ = strings.Cut(main, "\n}\n")
	if strings.Contains(main, "//line prelude/") {
		t.Errorf("main holds a prelude //line directive:\n%s", main)
	}
}
