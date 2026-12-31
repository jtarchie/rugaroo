package rugaroo

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// compileMemoBytes caps the memo's directory: a full run's programs are about 60 MB, so it holds some thirty compilers' worth.
const compileMemoBytes = 2 << 30

// compileMemo remembers what each program compiled to, so a run compiles only the programs something changed for (decision 633);
// nil where every program must compile: under -tags deep and with RUGAROO_NO_MRI_CACHE.
var compileMemo = sync.OnceValue(func() *OutputMemo {
	base, err := os.UserCacheDir()
	if err != nil || deepLane || os.Getenv("RUGAROO_NO_MRI_CACHE") != "" {
		return nil
	}
	return &OutputMemo{Dir: filepath.Join(base, "rugaroo-test", "compile")}
})

// memoContext is ctx for a compile the memo may answer: none in another lane, whose variables are not all in the memo's key. Asked per compile, as a test may set one for itself.
func memoContext(ctx context.Context) context.Context {
	memo := compileMemo()
	if memo == nil || !shapeLane() {
		return ctx
	}
	return WithOutputMemo(ctx, memo)
}

// TestMemoPerCompile: a test that sets a RUGAROO_ variable compiles for itself and leaves the memo on for the others.
func TestMemoPerCompile(t *testing.T) {
	if compileMemo() == nil || !shapeLane() {
		t.Skip("no compile memo in this lane")
	}
	t.Run("set", func(t *testing.T) {
		t.Setenv("RUGAROO_GEM_WARNINGS", "1")
		if memoContext(t.Context()) != t.Context() {
			t.Error("the memo answers a compile whose variables it does not key")
		}
	})
	if memoContext(t.Context()) == t.Context() {
		t.Error("the memo stays off after a test set a variable")
	}
}
