package main

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/rugaroo-ruby/rugaroo"
	"github.com/rugaroo-ruby/rugaroo/examples"
)

//go:embed web.html
var webPage []byte

// highlight.js 11.11.1 (BSD-3-Clause, notice in its banner), from cdnjs; its common bundle has Ruby and Go.
//
//go:embed highlight.min.js
var highlightJS []byte

const (
	webFile    = "main.rb"
	runTimeout = 10 * time.Second
	outputCap  = 1 << 20 // per stream
	maxSource  = 1 << 20
)

// webCmd serves a two-pane playground: Ruby in, generated Go out, plus a Run button (decision 102).
func webCmd(args []string) int {
	fset := flag.NewFlagSet("web", flag.ExitOnError)
	addr := fset.String("addr", "127.0.0.1:8080", "listen address; /run executes code, so keep it on loopback")
	static := fset.String("static", "", "instead of serving, write a static playground to this dir: index.html for any host, the rest for -assets")
	assets := fset.String("assets", "", "with -static: the URL (ending in /) that serves rugaroo.wasm, wasm_exec.js and examples.json")
	_ = fset.Parse(args) // ExitOnError
	if *static != "" {
		err := writeStatic(*static, *assets)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		return 0
	}
	host, _, err := net.SplitHostPort(*addr)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		fmt.Fprintln(os.Stderr, "warning: rugaroo web runs submitted code; anyone who can reach", *addr, "can run programs as you")
	}
	ln, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", *addr)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	fmt.Fprintf(os.Stderr, "rugaroo web: http://%s/\n", ln.Addr())
	srv := &http.Server{Handler: newWeb(host, runTimeout), ReadHeaderTimeout: 10 * time.Second}
	err = srv.Serve(ln)
	fmt.Fprintln(os.Stderr, err)
	return 1
}

type web struct {
	hosts   []string      // Host header names accepted: loopback plus -addr's, so a DNS-rebound name is refused
	timeout time.Duration // wall clock per /run
	mu      sync.Mutex    // ponytail: one Compile at a time (a local tool has one user); a pool if it's ever hosted
	mux     *http.ServeMux
}

func newWeb(host string, timeout time.Duration) *web {
	w := &web{hosts: []string{"localhost", "127.0.0.1", "::1", host}, timeout: timeout, mux: http.NewServeMux()}
	w.mux.HandleFunc("GET /{$}", func(rw http.ResponseWriter, _ *http.Request) {
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = rw.Write(webPage)
	})
	w.mux.HandleFunc("GET /highlight.min.js", func(rw http.ResponseWriter, _ *http.Request) {
		rw.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		_, _ = rw.Write(highlightJS)
	})
	w.mux.HandleFunc("GET /examples", w.examples)
	w.mux.HandleFunc("POST /compile", w.compile)
	w.mux.HandleFunc("POST /run", w.run)
	return w
}

// ServeHTTP refuses what a hostile page in the same browser could send: a foreign Host (DNS rebinding), a foreign Origin, or a non-JSON POST (a "simple" cross-site request skips the CORS preflight).
func (w *web) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	host, _, err := net.SplitHostPort(r.Host)
	if err != nil {
		host = r.Host
	}
	ct, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	origin := r.Header.Get("Origin")
	if !slices.Contains(w.hosts, host) || origin != "" && origin != "http://"+r.Host || r.Method == http.MethodPost && ct != "application/json" {
		http.Error(rw, "forbidden", http.StatusForbidden)
		return
	}
	defer func() { // compileWith turns compiler panics into errors; this covers the rest, as a result the page shows
		if p := recover(); p != nil {
			writeJSON(rw, runResult{Exit: -1, Error: fmt.Sprintf("rugaroo web: internal error: %v", p)})
		}
	}()
	w.mux.ServeHTTP(rw, r)
}

type example struct {
	Name string `json:"name"`
	Src  string `json:"src"`
}

func (w *web) examples(rw http.ResponseWriter, _ *http.Request) {
	out, err := loadExamples()
	if err != nil {
		http.Error(rw, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(rw, out)
}

func loadExamples() ([]example, error) {
	paths, _ := fs.Glob(examples.FS, "*/main.rb") // the pattern is constant, so no ErrBadPattern
	out := make([]example, 0, len(paths))
	for _, p := range paths {
		src, err := fs.ReadFile(examples.FS, p)
		if err != nil {
			return nil, fmt.Errorf("examples: %w", err)
		}
		if strings.Contains(string(src), "\nrequire_relative ") || strings.Contains(string(src), "\n# load_path: ") { // ponytail: the playground compiles one file; ship lib files in examples.json to show multi-file examples
			continue
		}
		out = append(out, example{Name: path.Base(path.Dir(p)), Src: string(src)})
	}
	return out, nil
}

// writeStatic writes the serverless playground: index.html for the web host, compiling with cmd/rugaroo-wasm fetched from assets, and examples.json for assets (rugaroo.wasm and wasm_exec.js come from scripts/deploy-web.sh).
func writeStatic(dir, assets string) error {
	u, err := url.Parse(assets)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || !strings.HasSuffix(assets, "/") || u.String() != assets { // round-trips only if nothing needed escaping (no <, ", space)
		return fmt.Errorf("-assets must be an http(s) URL ending in /, got %q", assets)
	}
	ex, err := loadExamples()
	if err != nil {
		return err
	}
	exJSON, err := json.Marshal(ex)
	if err != nil {
		return fmt.Errorf("examples: %w", err)
	}
	cfg := strconv.Quote(assets) // a Go quoted string is a JS one, and the round-trip check above rules out "</script>"
	// inlined: hosts lint a cross-origin <script src>, and Top Banana any .js outside functions/; escaped so nothing in it ends or comments the element
	hl := strings.NewReplacer("</script", `<\/script`, "<!--", `<\!--`).Replace(string(highlightJS))
	page := strings.Replace(string(webPage), `<script src="/highlight.min.js"></script>`,
		"<script>window.rugarooAssets = "+cfg+";</script>\n<script>"+hl+"</script>", 1)
	err = os.MkdirAll(dir, 0o750)
	for name, body := range map[string][]byte{"index.html": []byte(page), "examples.json": exJSON} {
		if err == nil {
			err = os.WriteFile(filepath.Join(dir, name), body, 0o600)
		}
	}
	if err != nil {
		return fmt.Errorf("static: %w", err)
	}
	return nil
}

type compileResult struct {
	Go       string   `json:"go"`
	User     string   `json:"user"` // Go from main.rb only: the prelude-hidden view
	Warnings []string `json:"warnings"`
	Error    string   `json:"error,omitempty"`
}

func (w *web) compile(rw http.ResponseWriter, r *http.Request) {
	src, ok := readSource(rw, r)
	if !ok {
		return
	}
	code, warnings, err := w.transpile(r.Context(), src)
	res := compileResult{Go: string(code), User: rugaroo.UserCode(code, webFile), Warnings: warnings}
	if err != nil {
		res.Error = err.Error()
	}
	writeJSON(rw, res)
}

func (w *web) transpile(ctx context.Context, src []byte) ([]byte, []string, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	err := ctx.Err()
	if err != nil {
		return nil, nil, fmt.Errorf("rugaroo web: %w", err) // superseded by a newer edit while queued
	}
	return rugaroo.Compile(ctx, webFile, src) //nolint:wrapcheck // already rugaroo-prefixed
}

type runResult struct {
	Stdout string `json:"stdout"`
	Stderr string `json:"stderr"`
	Exit   int    `json:"exit"`
	Error  string `json:"error,omitempty"` // compile/build failure or timeout; Stderr then holds go build's output
}

func (w *web) run(rw http.ResponseWriter, r *http.Request) {
	src, ok := readSource(rw, r)
	if !ok {
		return
	}
	code, warnings, err := w.transpile(r.Context(), src)
	var diag, stdout, stderr capped
	dir, err := buildModule(r.Context(), code, warnings, err, "", buildOpts{}, &diag)
	if dir != "" {
		defer func() { _ = os.RemoveAll(dir) }()
	}
	if err != nil {
		writeJSON(rw, runResult{Stderr: diag.String(), Exit: -1, Error: err.Error()})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), w.timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, filepath.Join(dir, "prog")) //nolint:gosec // the binary we just built
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "TMPDIR=" + dir} // submitted code must not read the developer's tokens (decision 102)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	cmd.WaitDelay = time.Second // a grandchild holding the pipes can't hang the request
	// ponytail: the timeout kills prog only; a grandchild (system("sleep 99")) outlives it. Setpgid + kill(-pid) in cmd.Cancel, unix-only.
	err = cmd.Run()
	res := runResult{Stdout: stdout.String(), Stderr: diag.String() + stderr.String()}
	var exit *exec.ExitError
	switch {
	case ctx.Err() != nil:
		res.Exit, res.Error = -1, fmt.Sprintf("killed after %v", w.timeout)
	case errors.As(err, &exit):
		res.Exit = exitStatus(exit)
	case err != nil:
		res.Exit, res.Error = -1, err.Error()
	}
	writeJSON(rw, res)
}

func readSource(rw http.ResponseWriter, r *http.Request) ([]byte, bool) {
	var req struct {
		Src string `json:"src"`
	}
	err := json.NewDecoder(http.MaxBytesReader(rw, r.Body, maxSource)).Decode(&req)
	if err != nil {
		http.Error(rw, err.Error(), http.StatusBadRequest)
		return nil, false
	}
	return []byte(req.Src), true
}

func writeJSON(rw http.ResponseWriter, v any) {
	rw.Header().Set("Content-Type", "application/json")
	err := json.NewEncoder(rw).Encode(v)
	if err != nil {
		fmt.Fprintln(os.Stderr, "rugaroo web:", err) // the client went away mid-response
	}
}

// capped keeps the first outputCap bytes and swallows the rest, so a chatty program neither blocks nor fills memory.
type capped struct {
	buf bytes.Buffer
	cut bool
}

func (c *capped) Write(p []byte) (int, error) {
	room := outputCap - c.buf.Len()
	c.cut = c.cut || len(p) > room
	c.buf.Write(p[:max(0, min(len(p), room))])
	return len(p), nil
}

func (c *capped) String() string {
	if c.cut {
		return c.buf.String() + "\n[output truncated at 1 MB]\n"
	}
	return c.buf.String()
}
