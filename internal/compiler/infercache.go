package compiler

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"

	"github.com/rugaroo-ruby/rugaroo/internal/boot"
)

// Decision 430: the rounds' result is kept on disk so an unchanged program compiles in one pass; any changed input compiles cold, as rounds started from a stale seed can end elsewhere.

var inferCacheOn atomic.Bool

// SetInferCache turns the inference cache on for this process; the CLI does, tests do not, so the oracle stays cold.
func SetInferCache(on bool) { inferCacheOn.Store(on) }

const inferCacheVersion = 11 // 11: every look at the disk, not only the files read (decision 633); 4: the solve's whole state, so a hit runs none (decision 510); 5: no_opt_store (decision 537); 6: no_fresh (decision 538); 7: Unstable's environment (decision 628); 8: void_open (decision 630); 9: mixed (decision 526); 10: a Method's Opt (decision 141)

// cachedType is a Type with its classes by Ruby name; decode builds placeholder classes that rehome resolves.
type cachedType struct {
	K    string       `json:"k"`
	N    string       `json:"n,omitempty"`
	T    string       `json:"t,omitempty"`
	A    []cachedType `json:"a,omitempty"`
	I    []cachedType `json:"i,omitempty"`
	R    *cachedType  `json:"r,omitempty"`
	S    *cachedType  `json:"s,omitempty"`
	P    bool         `json:"p,omitempty"`
	Rest bool         `json:"rest,omitempty"`
	Src  string       `json:"src,omitempty"`
	SP   string       `json:"sp,omitempty"`
	CN   int          `json:"cn,omitempty"`
	CA   int          `json:"ca,omitempty"`
	O    optArgs      `json:"o,omitempty"`
}

var errUncachedType = errors.New("type kind the inference cache does not store")

func encodeTypes(ts []Type) ([]cachedType, error) {
	if ts == nil {
		return nil, nil
	}
	out := make([]cachedType, len(ts))
	for i, t := range ts {
		ct, err := encodeType(t)
		if err != nil {
			return nil, err
		}
		out[i] = ct
	}
	return out, nil
}

// encodeRef is a field that may hold no type (a TFunc's Self, a void block's Ret).
func encodeRef(t Type) (*cachedType, error) {
	ct, err := encodeType(t)
	if err != nil || ct.K == "" {
		return nil, err
	}
	return &ct, nil
}

func encodeType(t Type) (cachedType, error) {
	switch t := t.(type) {
	case TStrBuf:
		panic(strBufUnhandled("encodeType"))
	case nil:
		return cachedType{}, nil
	case TClass:
		args, err := encodeTypes(t.Args)
		if err != nil {
			return cachedType{}, err
		}
		switch {
		case t.C.metaOf != nil:
			return cachedType{K: "meta", N: t.C.metaOf.RubyName, A: args}, nil
		case t.C.template != nil:
			inst, ierr := encodeTypes(t.C.instArgs)
			if ierr != nil {
				return cachedType{}, ierr
			}
			return cachedType{K: "inst", N: t.C.RubyName, T: t.C.template.RubyName, A: args, I: inst}, nil
		}
		return cachedType{K: "class", N: t.C.RubyName, A: args}, nil
	case TOpt:
		e, err := encodeRef(t.Elem)
		if err != nil {
			return cachedType{}, err
		}
		return cachedType{K: "opt", R: e}, nil
	case TTuple:
		es, err := encodeTypes(t.Elems)
		if err != nil {
			return cachedType{}, err
		}
		return cachedType{K: "tuple", A: es}, nil
	case TUnion:
		ms, err := encodeTypes(t.Members)
		if err != nil {
			return cachedType{}, err
		}
		return cachedType{K: "union", A: ms}, nil
	case TFunc:
		ps, err := encodeTypes(t.Params)
		if err != nil {
			return cachedType{}, err
		}
		r, err := encodeRef(t.Ret)
		if err != nil {
			return cachedType{}, err
		}
		s, err := encodeRef(t.Self)
		if err != nil {
			return cachedType{}, err
		}
		return cachedType{K: "func", A: ps, R: r, S: s, P: t.Proc, Rest: t.Rest, Src: string(t.Src), SP: string(t.SelfPending), CN: t.Curry.N, CA: t.Curry.At, O: t.Opt}, nil
	case TVar:
		return cachedType{K: "var", N: t.Name}, nil
	case TAny:
		return cachedType{K: "any"}, nil
	case TNil:
		return cachedType{K: "nil"}, nil
	case TVoid:
		return cachedType{K: "void"}, nil
	}
	return cachedType{}, fmt.Errorf("%w: %T", errUncachedType, t)
}

func decodeTypes(cs []cachedType) []Type {
	if cs == nil {
		return nil
	}
	out := make([]Type, len(cs))
	for i := range cs {
		out[i] = decodeType(&cs[i])
	}
	return out
}

func decodeType(c *cachedType) Type {
	if c == nil {
		return nil
	}
	switch c.K {
	case "":
		return nil
	case "class":
		return TClass{C: &Class{RubyName: c.N}, Args: decodeTypes(c.A)}
	case "meta":
		return TClass{C: &Class{metaOf: &Class{RubyName: c.N}}, Args: decodeTypes(c.A)}
	case "inst":
		return TClass{C: &Class{RubyName: c.N, template: &Class{RubyName: c.T}, instArgs: decodeTypes(c.I)}, Args: decodeTypes(c.A)}
	case "opt":
		return TOpt{Elem: decodeType(c.R)}
	case "tuple":
		return TTuple{Elems: decodeTypes(c.A)}
	case "union":
		return TUnion{Members: decodeTypes(c.A)}
	case "func":
		return TFunc{Params: decodeTypes(c.A), Ret: decodeType(c.R), Self: decodeType(c.S), Proc: c.P, Rest: c.Rest, Src: lambdaSrc(c.Src), SelfPending: pendingKey(c.SP), Curry: curryAt{c.CN, c.CA}, Opt: c.O}
	case "var":
		return TVar{Name: c.N}
	case "nil":
		return TNil{}
	case "void":
		return TVoid{}
	}
	return TAny{}
}

// inferCacheFile: the instance list and input hashes ride along, since a hit without them restarts or goes stale.
type inferCacheFile struct {
	Version   int                       `json:"version"`
	Boot      string                    `json:"boot"`
	Inputs    map[string]string         `json:"inputs"`
	Types     map[pendingKey]cachedType `json:"types"`
	NoUnion   []pendingKey              `json:"no_union,omitempty"`
	None      []pendingKey              `json:"none,omitempty"`
	NoDrop    []pendingKey              `json:"no_drop,omitempty"`
	From      map[pendingKey]string     `json:"from,omitempty"`
	Instances []string                  `json:"instances,omitempty"`
	Refine    map[string]*refineRecord  `json:"refine,omitempty"` // refineIvars' outcome per final-pass kind (decision 433)
	// what else the last final pass read of the solves (decision 510): a hit is that pass, so it must see all of it
	HardAny      []pendingKey              `json:"hard_any,omitempty"`
	GraphForce   []pendingKey              `json:"graph_force,omitempty"`
	NoOptStore   []pendingKey              `json:"no_opt_store,omitempty"`
	NoFresh      []pendingKey              `json:"no_fresh,omitempty"`
	Mixed        []pendingKey              `json:"mixed,omitempty"`
	MixedRepairs int                       `json:"mixed_repairs,omitempty"`
	VoidOpen     []pendingKey              `json:"void_open,omitempty"`
	OptRepairs   int                       `json:"opt_repairs,omitempty"`
	GraphKeep    map[pendingKey]cachedType `json:"graph_keep,omitempty"`
	GraphRepairs int                       `json:"graph_repairs,omitempty"`
	WidenRedo    int                       `json:"widen_redo,omitempty"`
	Settling     bool                      `json:"settling,omitempty"`
	Resolved     bool                      `json:"resolved,omitempty"`
	Recv         map[string]cachedType     `json:"recv,omitempty"`     // callRecv by callKey
	Branches     map[string]string         `json:"branches,omitempty"` // branchReads
	Unstable     []boot.Unstable           `json:"unstable,omitempty"` // the boot's values Boot leaves out: another run makes them otherwise (decision 626)
}

// binaryID is the hash of the running compiler: a cache from another build (another prelude, other rules) never loads.
var binaryID = sync.OnceValue(func() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	f, err := os.Open(exe) //nolint:gosec // our own executable
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	_, err = io.Copy(h, f)
	if err != nil {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil))
})

// inferCachePath names a program's cache by compiler, sources and options; "" when there is no cache dir.
func inferCachePath(sources []Source, opts *options) string {
	id := binaryID()
	base, err := os.UserCacheDir()
	if id == "" || err != nil {
		return ""
	}
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%s\n%d\n", id, inferCacheVersion)
	for _, s := range sources {
		_, _ = fmt.Fprintf(h, "src %s\n", s.Name) // by name: a traced entry's path is its content hash, which a changed file list moves
		disk, err := os.ReadFile(s.Path)
		if err != nil || !bytes.Equal(disk, s.Src) { // no input the manifest can check: the playground's text (decision 633)
			_, _ = fmt.Fprintf(h, "text %x\n", sha256.Sum256(s.Src))
		}
	}
	env := opts.env // what changes the output, not the diagnostics
	env.NoWasmCache, env.InferDebug, env.Timing, env.ErrStack, env.GemWarnings, env.PruneDebug, env.PruneWhy, env.UntypedWhy = false, false, false, false, false, false, false, false
	env.DispatchDebug, env.GopoisonDump, env.ArmDebug, env.NoOutputCache, env.CacheMaxMB = "", "", false, false, ""
	_, _ = fmt.Fprintf(h, "lp %q\ngems %q\n%v %v %v %v %v\n%#v\n", opts.loadPath, opts.gemDirs, opts.mainLast, opts.allLibs, opts.skipTests, opts.noPrune, opts.purego, env)
	return filepath.Join(base, "rugaroo", "infer", hex.EncodeToString(h.Sum(nil))[:32]+".json")
}

// bootHash is the hash of m, opts.boot without the values that differ each run.
func bootHash(opts *options, m *boot.Manifest) string {
	var b any = m
	if m != nil { // branches are keyed by what the compile read of them (branchReads): what a method body MRI ran during boot took varies run to run (cuba's net/protocol.rb:197)
		bm := *m
		bm.Branches = nil
		bm.ClassState = slices.Clone(m.ClassState)
		for i := range bm.ClassState {
			bm.ClassState[i] = boot.ClassStateInfo{Owner: m.ClassState[i].Owner, Ivar: m.ClassState[i].Ivar} // all a compile reads: what it holds can be random, or the environment's
		}
		bm.EnvReads, bm.EnvOrder, bm.DefineMethods, bm.Evals = nil, nil, slices.Clone(m.DefineMethods), slices.Clone(m.Evals) // which variables a line read can depend on their values (`ENV["A"] || ENV["B"]`)
		for i := range bm.DefineMethods {
			bm.DefineMethods[i].Env = nil
		}
		for i := range bm.Evals {
			bm.Evals[i].Env = nil
		}
		b = &bm
	}
	data, err := json.Marshal(struct {
		B any `json:"b"`
		A any `json:"a"`
	}{b, opts.autoloaded})
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(bootNoise.ReplaceAll(data, nil)) // MRI's object addresses and the hook's temp dir differ every run
	return hex.EncodeToString(sum[:])
}

var bootNoise = regexp.MustCompile(`0x[0-9a-f]{8,}|rugaroo-(?:boot|trace)-[0-9]+`)

// cacheInputs is every look the compile took at the disk, and each source's own file.
func (c *Compiler) cacheInputs() map[string]string {
	if c.disk == nil {
		return nil
	}
	out := c.disk.seen()
	for _, f := range c.files {
		if f.isPrelude() {
			continue
		}
		p := f.path
		if p == "" {
			p = f.Name
		}
		if _, ok := out[p]; !ok && filepath.IsAbs(p) {
			out[p] = diskState(p)
		}
	}
	return out
}

func readInferCache(path string) *inferCacheFile {
	data, err := os.ReadFile(path) //nolint:gosec // under the user cache dir
	if err != nil {
		return nil
	}
	var cf inferCacheFile
	if json.Unmarshal(data, &cf) != nil || cf.Version != inferCacheVersion {
		return nil
	}
	return &cf
}

// changed lists the inputs whose content differs now; a different boot manifest changes everything ("").
func (cf *inferCacheFile) changed(ctx context.Context, opts *options) []string {
	m := maskedBoot(ctx, opts.boot, cf.Unstable)
	if cf.Boot != bootHash(opts, m) {
		return []string{""}
	}
	if len(cf.Branches) > 0 {
		var bs []boot.BranchInfo
		if m != nil {
			bs = m.Branches
		}
		idx := indexBranches(bs)
		for _, k := range slices.Sorted(maps.Keys(cf.Branches)) {
			if parseBranchRan(idx, k) != cf.Branches[k] {
				return []string{"boot branch " + k}
			}
		}
	}
	var out []string
	for _, p := range slices.Sorted(func(yield func(string) bool) {
		for p := range cf.Inputs {
			if !yield(p) {
				return
			}
		}
	}) {
		if diskState(p) != cf.Inputs[p] {
			out = append(out, p)
		}
	}
	return out
}

func (cf *inferCacheFile) inference() *inference {
	inf := &inference{types: map[pendingKey]Type{}, from: cf.From}
	for k, ct := range cf.Types {
		inf.types[k] = decodeType(&ct)
	}
	set := func(ks []pendingKey) map[pendingKey]bool {
		m := map[pendingKey]bool{}
		for _, k := range ks {
			m[k] = true
		}
		return m
	}
	inf.none, inf.noUnion, inf.noDrop = set(cf.None), set(cf.NoUnion), set(cf.NoDrop)
	inf.hardAny, inf.graphForce, inf.noOptStore, inf.noFresh = set(cf.HardAny), set(cf.GraphForce), set(cf.NoOptStore), set(cf.NoFresh)
	inf.mixed, inf.mixedRepairs = set(cf.Mixed), cf.MixedRepairs
	inf.voidOpen = set(cf.VoidOpen)
	inf.optStoreRepairs = cf.OptRepairs
	inf.graphRepairs, inf.settling, inf.resolved = cf.GraphRepairs, cf.Settling, cf.Resolved
	if cf.GraphKeep != nil {
		inf.graphKeep = map[pendingKey]Type{}
		for k, ct := range cf.GraphKeep {
			inf.graphKeep[k] = decodeType(&ct)
		}
	}
	inf.recvAt = map[string]Type{}
	for k, ct := range cf.Recv {
		inf.recvAt[k] = decodeType(&ct)
	}
	return inf
}

// noteRecv records a final-pass lookup of the solve's receiver types under its stable key.
func (inf *inference) noteRecv(k string, t Type, ok bool) {
	if !ok {
		_, found := inf.recvUsed[k]
		inf.recvBad = inf.recvBad || found
		if inf.recvMiss == nil {
			inf.recvMiss = map[string]bool{}
		}
		inf.recvMiss[k] = true
		return
	}
	if old, found := inf.recvUsed[k]; found && !sameType(old, t) || inf.recvMiss[k] {
		inf.recvBad = true
	}
	if inf.recvUsed == nil {
		inf.recvUsed = map[string]Type{}
	}
	inf.recvUsed[k] = t
}

func sameType(a, b Type) bool {
	x, err1 := encodeType(a)
	y, err2 := encodeType(b)
	return err1 == nil && err2 == nil && sameCached(x, y)
}

// encodeRecv: an unstorable type becomes untyped, which recvClasses reads as no receiver type.
func encodeRecv(inf *inference) (map[string]cachedType, error) {
	if inf.recvBad {
		return nil, fmt.Errorf("%w: one call key both found and missed a receiver type", errUncached)
	}
	used := inf.recvUsed
	if inf.recvAt != nil { // a hit's own lookups read recvAt
		used = inf.recvAt
	}
	out := map[string]cachedType{}
	for k, t := range used {
		ct, err := encodeType(t)
		if err != nil {
			ct = cachedType{K: "any"}
		}
		out[k] = ct
	}
	return out, nil
}

var errUncached = errors.New("not cached")

// saveInferCache reports why a compile left no cache entry (RUGAROO_TIMING).
func sameCached(a, b cachedType) bool {
	x, err1 := json.Marshal(a)
	y, err2 := json.Marshal(b)
	return err1 == nil && err2 == nil && bytes.Equal(x, y)
}

func saveInferCache(path string, opts *options) {
	err := writeInferCache(path, opts)
	if err != nil && opts.env.Timing {
		fmt.Fprintf(os.Stderr, "rugaroo: infer cache: not saved: %v\n", err)
	}
}

func writeInferCache(path string, opts *options) error {
	inf := opts.infer
	if inf == nil || path == "" {
		return nil // nothing was inferred: a program with no pending keys has nothing to keep
	}
	cf := inferCacheFile{Version: inferCacheVersion, Boot: bootHash(opts, opts.boot), Unstable: opts.unstable, Inputs: opts.inputs, Branches: opts.branchReads, Types: map[pendingKey]cachedType{}, From: inf.from, Instances: opts.instances, Refine: opts.refineOut}
	for k, t := range inf.types {
		ct, err := encodeType(t)
		if err != nil {
			return fmt.Errorf("%s: %w", k, err) // no cache: one missing key would run the solves
		}
		cf.Types[k] = ct
	}
	keys := func(m map[pendingKey]bool) []pendingKey {
		var out []pendingKey
		for k, v := range m {
			if v {
				out = append(out, k)
			}
		}
		slices.Sort(out)
		return out
	}
	cf.None, cf.NoUnion, cf.NoDrop = keys(inf.none), keys(inf.noUnion), keys(inf.noDrop)
	cf.HardAny, cf.GraphForce, cf.NoOptStore, cf.NoFresh = keys(inf.hardAny), keys(inf.graphForce), keys(inf.noOptStore), keys(inf.noFresh)
	cf.Mixed, cf.MixedRepairs = keys(inf.mixed), inf.mixedRepairs
	cf.VoidOpen = keys(inf.voidOpen)
	cf.OptRepairs = inf.optStoreRepairs
	cf.GraphRepairs, cf.WidenRedo, cf.Settling, cf.Resolved = inf.graphRepairs, opts.widenRedo, inf.settling, inf.resolved
	if inf.graphKeep != nil {
		cf.GraphKeep = map[pendingKey]cachedType{}
		for k, t := range inf.graphKeep {
			ct, err := encodeType(t)
			if err != nil {
				return fmt.Errorf("%s: %w", k, err)
			}
			cf.GraphKeep[k] = ct
		}
	}
	recv, err := encodeRecv(inf)
	if err != nil {
		return err
	}
	cf.Recv = recv
	data, err := json.Marshal(cf)
	if err != nil {
		return fmt.Errorf("infer cache: %w", err)
	}
	writeAtomic(path, data)
	evictLRU(filepath.Dir(path), opts.env.cacheMax()/4, path) // a quarter of the output cache's budget: rubocop's entry is 15 MB beside its 87 MB of Go
	return nil
}

// compile answers from the output cache when every input is as the stored compile saw it (decisions 430, 510).
func compile(ctx context.Context, preludeFS fs.FS, sources []Source, opts *options) ([]byte, error) {
	memo := outputMemo(ctx)
	if !inferCacheOn.Load() && memo == nil || opts.seed != nil || opts.infer != nil || uncachedDebug() {
		return compileCold(ctx, preludeFS, sources, opts)
	}
	opts.env = loadEnv()
	opts.disk = &disk{}
	path := inferCachePath(sources, opts)
	outPath := ""
	if !opts.env.NoOutputCache && !opts.env.diagnostic() {
		outPath = outputCachePath(path, sources, opts)
	}
	if memo != nil {
		return memo.compile(ctx, preludeFS, sources, opts, outPath)
	}
	if out, ok, err := readOutputCache(ctx, outPath, opts); ok {
		if opts.env.Timing {
			fmt.Fprintf(os.Stderr, "rugaroo: output cache: hit, %d inputs\n", len(opts.inputs))
		}
		return out, err
	}
	out, err := opts.finish(compileInferCached(ctx, preludeFS, sources, opts, path))
	if err == nil {
		saveOutputCache(outPath, out, opts)
		evictLRU(filepath.Dir(outPath), opts.env.cacheMax(), outPath)
	}
	return out, err
}

// compileCold compiles with no cache, neither read nor written.
func compileCold(ctx context.Context, preludeFS fs.FS, sources []Source, opts *options) ([]byte, error) {
	err := opts.settleBoot(ctx)
	if err != nil {
		return nil, err
	}
	return opts.finish(compileFresh(ctx, preludeFS, sources, opts))
}

// uncachedDebug: a diagnostic that reports from the solves or the rounds' reasons, which a hit does not run.
func uncachedDebug() bool {
	for _, v := range []string{"RUGAROO_UNTYPED_REPORT", "RUGAROO_TYPEGRAPH_STOP", "RUGAROO_TYPEGRAPH_DUMP", "RUGAROO_TYPEGRAPH_SHOW", "RUGAROO_TYPEGRAPH_CHECK", "RUGAROO_CODEGEN_CHECK", "RUGAROO_FLOW_LOCALS_MEASURE", "RUGAROO_STRBUF_WHY", "RUGAROO_STRBUF_REPORT"} {
		if os.Getenv(v) != "" {
			return true
		}
	}
	return false
}

// finish runs opts.post on a compile's output.
func (o *options) finish(out []byte, err error) ([]byte, error) {
	if err != nil || o.post == nil {
		return out, err
	}
	return o.post(out), nil
}

// compileInferCached retries any error from a cached start cold, so the cache can only save time.
func compileInferCached(ctx context.Context, preludeFS fs.FS, sources []Source, opts *options, path string) ([]byte, error) {
	cf := readInferCache(path)
	if cf != nil && path != "" {
		if changed := cf.changed(ctx, opts); len(changed) > 0 { // liquid: a seed-started round typed ResourceLimits#render_length untyped, cold Integer?
			if opts.env.Timing {
				fmt.Fprintf(os.Stderr, "rugaroo: infer cache: %d of %d inputs changed (%s ...): compiling cold\n", len(changed), len(cf.Inputs), changed[0])
			}
			cf = nil
		}
	}
	if cf != nil {
		opts.maskBoot(ctx, cf.Unstable) // boot is what the stored compile saw but for these, so no second one is needed
		opts.infer, opts.instances, opts.refineIn = cf.inference(), slices.Clone(cf.Instances), cf.Refine
		opts.cacheHit, opts.widenRedo, opts.branchReads = true, cf.WidenRedo, maps.Clone(cf.Branches) // the solves' reads typed what the hit reuses
		if opts.env.Timing {
			fmt.Fprintf(os.Stderr, "rugaroo: infer cache: hit, %d keys\n", len(cf.Types))
		}
		out, err := compileFresh(ctx, preludeFS, sources, opts)
		if err == nil {
			err = cf.sameInputs(opts.inputs)
		}
		opts.cacheHit = false
		if err == nil {
			saveInferCache(path, opts)
			return out, nil
		}
		if opts.env.Timing {
			fmt.Fprintf(os.Stderr, "rugaroo: infer cache: cached start failed (%v); compiling cold\n", err)
		}
		opts.unmaskBoot()
		opts.infer, opts.instances, opts.instAt, opts.refineIn, opts.refineOut = nil, nil, nil, nil, nil
		opts.warnings, opts.skipped, opts.goFuncs, opts.instRestarts, opts.widenRedo, opts.branchReads = nil, nil, nil, 0, 0, nil
	}
	err := opts.settleBoot(ctx)
	if err != nil {
		return nil, err
	}
	out, err := compileFresh(ctx, preludeFS, sources, opts)
	if err == nil && len(opts.strSeeds) == 0 { // ponytail: a mutable-String compile keeps no inference; the output cache still answers it
		saveInferCache(path, opts)
	}
	return out, err
}

var errInputsMoved = errors.New("the compile read a file the cached one did not")

// sameInputs: a file the hit read that the cold compile did not may hold keys no stored solve typed, so the hit does not stand.
func (cf *inferCacheFile) sameInputs(now map[string]string) error {
	for p, h := range now {
		if old, ok := cf.Inputs[p]; !ok || old != h {
			return fmt.Errorf("%w: %s", errInputsMoved, p)
		}
	}
	return nil
}

const outputCacheVersion = 3 // 2: Unstable's environment (decision 628); 3: every look at the disk (decision 633)

// outputCacheHeader is the first line of an output cache entry; the formatted Go follows it.
type outputCacheHeader struct {
	Version  int               `json:"version"`
	Boot     string            `json:"boot"`
	Inputs   map[string]string `json:"inputs"`
	Branches map[string]string `json:"branches,omitempty"`
	Unstable []boot.Unstable   `json:"unstable,omitempty"`
	Warnings []string          `json:"warnings,omitempty"`
	Skipped  []SkippedTest     `json:"skipped,omitempty"`
	Error    string            `json:"error,omitempty"` // the program does not compile: only an OutputMemo stores one
	Gzip     bool              `json:"gzip,omitempty"`  // the Go is compressed: an OutputMemo's, which hold hundreds of programs per compiler
}

// outputCachePath adds to the inference cache's key what changes the Go but not the types: source text, all RUGAROO_* but timing, gocheck's toolchain.
func outputCachePath(inferPath string, sources []Source, opts *options) string {
	if inferPath == "" {
		return ""
	}
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%s\n%d\n", filepath.Base(inferPath), outputCacheVersion)
	wd, _ := os.Getwd()
	_, _ = fmt.Fprintf(h, "wd %s\n", wd) // -I and gem directories may be relative
	for _, s := range sources {
		sum := sha256.Sum256(s.Src)
		_, _ = fmt.Fprintf(h, "src %s %q %x\n", s.Name, sourceName(s), sum) // the path too: the same main.rb in two directories requires each one's own lib.rb (decision 633)
	}
	env := opts.env
	env.Timing, env.NoWasmCache, env.NoOutputCache, env.CacheMaxMB = false, false, false, ""
	_, _ = fmt.Fprintf(h, "%#v\n%v\n", env, opts.pruneGems)
	if opts.post != nil {
		_, _ = fmt.Fprintf(h, "go %s\n", goToolchain())
	}
	return filepath.Join(filepath.Dir(filepath.Dir(inferPath)), "out", hex.EncodeToString(h.Sum(nil))[:32]+".go")
}

// goToolchain is the go command's version and GOROOT, whose standard library gocheck's importer reads.
var goToolchain = sync.OnceValue(func() string {
	out, err := exec.CommandContext(context.Background(), "go", "env", "GOVERSION", "GOROOT").Output()
	if err != nil {
		return "none"
	}
	return string(out)
})

// readOutputCache is the stored answer, the Go or the program's compile error; ok is false when there is none that stands.
func readOutputCache(ctx context.Context, path string, opts *options) (code []byte, ok bool, err error) {
	if path == "" {
		return nil, false, nil
	}
	data, rerr := os.ReadFile(path) //nolint:gosec // under the user cache dir
	if rerr != nil {
		return nil, false, nil //nolint:nilerr // no entry: the caller compiles
	}
	head, code, cut := bytes.Cut(data, []byte("\n"))
	var hd outputCacheHeader
	if !cut || json.Unmarshal(head, &hd) != nil || hd.Version != outputCacheVersion {
		return nil, false, nil //nolint:nilerr // a header that does not parse is no entry
	}
	if hd.Gzip {
		code, rerr = gunzip(code)
		if rerr != nil {
			return nil, false, nil //nolint:nilerr // a damaged entry is none
		}
	}
	cf := inferCacheFile{Boot: hd.Boot, Inputs: hd.Inputs, Branches: hd.Branches, Unstable: hd.Unstable}
	if changed := cf.changed(ctx, opts); len(changed) > 0 {
		if opts.env.Timing {
			fmt.Fprintf(os.Stderr, "rugaroo: output cache: %d of %d inputs changed (%s ...)\n", len(changed), len(hd.Inputs), changed[0])
		}
		return nil, false, nil
	}
	opts.warnings, opts.skipped, opts.inputs, opts.branchReads = hd.Warnings, hd.Skipped, hd.Inputs, hd.Branches
	now := time.Now()
	_ = os.Chtimes(path, now, now) // the mtime is the last use, which evictLRU keeps longest
	if hd.Error != "" {
		return nil, true, compileError{msg: hd.Error}
	}
	return code, true, nil
}

func saveOutputCache(path string, out []byte, opts *options) {
	storeOutput(path, out, nil, false, opts)
}

func storeOutput(path string, out []byte, failed error, zip bool, opts *options) {
	if path == "" || opts.inputs == nil {
		return
	}
	hd := outputCacheHeader{Version: outputCacheVersion, Boot: bootHash(opts, opts.boot), Unstable: opts.unstable, Inputs: opts.inputs, Branches: opts.branchReads, Warnings: opts.warnings, Skipped: opts.skipped, Gzip: zip}
	if failed != nil {
		hd.Error, out = failed.Error(), nil
	}
	if zip {
		out = gzipped(out)
	}
	head, err := json.Marshal(hd)
	if err != nil {
		return
	}
	writeAtomic(path, slices.Concat(head, []byte("\n"), out))
}

const defaultCacheMax = 2 << 30

// cacheMax is the output cache's byte budget: RUGAROO_CACHE_MAX_MB, else 2 GB.
func (e envConfig) cacheMax() int64 {
	mb, err := strconv.ParseInt(e.CacheMaxMB, 10, 64)
	if err != nil || mb <= 0 {
		return defaultCacheMax
	}
	return mb << 20
}

// evictLRU drops dir's oldest-used entries (mtime, touched on a hit) past maxBytes; no lock: an open reader keeps its file, a later one misses and compiles.
func evictLRU(dir string, maxBytes int64, keep string) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type entry struct {
		path string
		size int64
		mod  time.Time
	}
	var all []entry
	var total int64
	for _, de := range ents {
		info, ierr := de.Info()
		if ierr != nil || !info.Mode().IsRegular() {
			continue
		}
		p := filepath.Join(dir, de.Name())
		if strings.HasPrefix(de.Name(), "entry-") && time.Since(info.ModTime()) > time.Hour { // a writer that died before its rename
			_ = os.Remove(p)
			continue
		}
		total += info.Size()
		all = append(all, entry{p, info.Size(), info.ModTime()})
	}
	if total <= maxBytes {
		return
	}
	slices.SortFunc(all, func(a, b entry) int { return a.mod.Compare(b.mod) })
	for _, e := range all {
		if total <= maxBytes {
			return
		}
		if e.path == keep || strings.HasPrefix(filepath.Base(e.path), "entry-") {
			continue
		}
		if os.Remove(e.path) == nil {
			total -= e.size
		}
	}
}

// writeAtomic: a concurrent compile reads the old entry or the new, never a part.
func writeAtomic(path string, data []byte) {
	dir := filepath.Dir(path)
	if os.MkdirAll(dir, 0o700) != nil {
		return
	}
	tmp, err := os.CreateTemp(dir, "entry-*")
	if err != nil {
		return
	}
	_, werr := tmp.Write(data)
	cerr := tmp.Close()
	if werr != nil || cerr != nil || os.Rename(tmp.Name(), path) != nil {
		_ = os.Remove(tmp.Name())
	}
}

// callKey names a call across processes: its file, span and method name.
func callKey(f *File, call *parser.CallNode) string {
	return f.cacheName() + ":" + strconv.Itoa(call.Location.StartOffset) + ":" + strconv.Itoa(call.Location.Length) + ":" + call.Name
}

// cacheName is f's name, and for generated source (each Struct's members share their file's name and offsets) its line and text.
func (f *File) cacheName() string {
	if !f.synth {
		return f.Name
	}
	if f.synthKey == "" {
		sum := sha256.Sum256(f.Src)
		f.synthKey = f.Name + "#" + strconv.Itoa(f.pinLine) + "#" + hex.EncodeToString(sum[:8])
	}
	return f.synthKey
}

// bootReads is the map each pass notes the boot branches it reads in.
func (o *options) bootReads() map[string]string {
	if o.branchReads == nil {
		o.branchReads = map[string]string{}
	}
	return o.branchReads
}

// parseBranchRan is branchRan of the branch whose branchKey string is k.
func parseBranchRan(idx map[branchKey]boot.BranchInfo, k string) string {
	i := strings.LastIndexByte(k, ':')
	loc, ok := boot.ParseLoc(k[:max(i, 0)])
	col, err := strconv.Atoi(k[i+1:])
	if i < 0 || !ok || err != nil {
		return "?"
	}
	b, seen := idx[branchKey{Loc: loc, col: col}]
	return branchRan(b, seen)
}
