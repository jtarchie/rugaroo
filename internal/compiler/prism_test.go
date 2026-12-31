package compiler

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"io"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/rugaroo-ruby/go-ruby-prism/wasm"
	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/imports/wasi_snapshot_preview1"
)

// TestPrismWasm: prismwasm.go, the compiler's go-ruby-prism, vendored/prism, prismVersion and prelude/prism.rb are one prism release (decisions 427, 513, 514).
func TestPrismWasm(t *testing.T) {
	t.Parallel()
	src, err := os.ReadFile("../../prelude/go/prismwasm.go")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`const rbPrismWasm = "([^"]+)"`).FindSubmatch(src)
	if m == nil {
		t.Fatal("prismwasm.go has no rbPrismWasm")
	}
	gz, err := gzip.NewReader(base64.NewDecoder(base64.StdEncoding, bytes.NewReader(m[1])))
	if err != nil {
		t.Fatal(err)
	}
	bin, err := io.ReadAll(gz)
	if err != nil {
		t.Fatal(err)
	}
	sum := regexp.MustCompile(`sha256 ([0-9a-f]{64})`).FindSubmatch(src)
	if sum == nil {
		t.Fatal("prismwasm.go's comment names no sha256: run scripts/prism-wasm")
	}
	if got := sha256.Sum256(bin); hex.EncodeToString(got[:]) != string(sum[1]) {
		t.Fatalf("prismwasm.go's bytes are not the sha256 its comment records (%x): run scripts/prism-wasm", got)
	}
	if !bytes.Equal(bin, wasm.Bytes()) {
		t.Fatal("prismwasm.go is not go-ruby-prism's prism.wasm, the compiler's parser (decision 514): run scripts/prism-wasm")
	}
	ctx := context.Background()
	rt := wazero.NewRuntime(ctx)
	defer func() { _ = rt.Close(ctx) }()
	wasi_snapshot_preview1.MustInstantiate(ctx, rt)
	mod, err := rt.InstantiateWithConfig(ctx, bin, wazero.NewModuleConfig().WithStartFunctions("_initialize"))
	if err != nil {
		t.Fatal(err)
	}
	helper, err := os.ReadFile("../../prelude/go/prism.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range regexp.MustCompile(`"((?:pm_\w+)|malloc|free|_initialize)"`).FindAllSubmatch(helper, -1) {
		if mod.ExportedFunction(string(name[1])) == nil {
			t.Errorf("prism.wasm does not export %s, which prelude/go/prism.go calls: add it to scripts/prism-wasm", name[1])
		}
	}
	out, err := mod.ExportedFunction("pm_version").Call(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ver, _ := mod.Memory().Read(uint32(out[0]), uint32(len(prismVersion)+1)) //nolint:gosec // a wasm32 pointer
	if string(ver) != prismVersion+"\x00" {
		t.Errorf("prism.wasm is %q, prismVersion %q", ver, prismVersion)
	}
	serialize, err := os.ReadFile("../../vendored/prism/lib/prism/serialize.rb")
	if err != nil {
		t.Fatal(err)
	}
	var parts []string
	for _, k := range []string{"MAJOR", "MINOR", "PATCH"} {
		if m := regexp.MustCompile(k + `_VERSION = (\d+)`).FindSubmatch(serialize); m != nil {
			parts = append(parts, string(m[1]))
		}
	}
	if got := strings.Join(parts, "."); got != prismVersion {
		t.Errorf("vendored/prism is %s, prismVersion %s: run scripts/vendor-prism %s", got, prismVersion, prismVersion)
	}
	rb, err := os.ReadFile("../../prelude/prism.rb")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(rb, []byte(`VERSION = "`+prismVersion+`"`)) {
		t.Errorf("prelude/prism.rb's VERSION is not %s", prismVersion)
	}
}
