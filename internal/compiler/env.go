package compiler

import "os"

// envConfig is the RUGAROO_* environment, read once per compile (not per process) so a test's t.Setenv is seen; flags are "non-empty".
type envConfig struct {
	NoWasmCache   bool   // RUGAROO_NO_WASM_CACHE: no wazero compilation cache for prism.wasm
	InferDebug    bool   // RUGAROO_INFER_DEBUG: what each inference round typed and could not compile
	ConstDebug    bool   // RUGAROO_CONST_DEBUG: why a gem constant was left nil (decision 205), even when a discarded pass found it
	Timing        bool   // RUGAROO_TIMING: per-phase durations on stderr
	ErrStack      bool   // RUGAROO_ERR_STACK: the Go stack of whatever pass raised an error
	AllLibs       bool   // RUGAROO_ALL_LIBS: load every prelude lib, required or not
	GemWarnings   bool   // RUGAROO_GEM_WARNINGS: print gem files' warnings too
	PruneDebug    bool   // RUGAROO_PRUNE_DEBUG: why gem pruning reached each method name
	Library       bool   // RUGAROO_LIBRARY: keep every public method of the user files and list them in a trailing rugaroo:api comment (decision 597)
	StableGems    bool   // RUGAROO_STABLE_GEMS: a gem's parameter holding a class of the program's own is untyped, so the gem's Go does not name it; `rugaroo test` sets it (decision 636)
	NoPrune       bool   // RUGAROO_NO_PRUNE: keep every declaration
	PruneWhy      bool   // RUGAROO_PRUNE_WHY: the keep chains of the pruner
	KeepGoing     bool   // RUGAROO_KEEP_GOING: record a collect error and go on
	DispatchDebug string // RUGAROO_DISPATCH_DEBUG: "all", or any other non-empty value for Kernel/Object/module owners
	TreeCheck     bool   // RUGAROO_TREE_CHECK: report each def whose syntax tree a pass rewrote in place (decision 478)
	NoFileReuse   bool   // RUGAROO_NO_FILE_REUSE: parse the sources again in every round and pass (A/B for decision 479)
	InferGeneric  bool   // RUGAROO_INFER_GENERIC: a user parameter whose calls disagree takes a type parameter (decision 503)
	ArmDebug      bool   // RUGAROO_ARM_DEBUG: print why an arm of an untyped receiver's block call does not compile
	GopoisonDump  string // RUGAROO_GOPOISON_DUMP: path prefix for the Go before rejected gem methods become stubs
	DynCount      bool   // RUGAROO_DYN_COUNT: each dynamic call site counts its executions; the binary writes them to $RUGAROO_DYN_HITS at exit (dynhits.go)
	DynTypes      bool   // RUGAROO_DYN_COUNT=types: and the Go type of every receiver each site saw
	UntypedWhy    bool   // RUGAROO_UNTYPED_WHY: each dynamic-call warning names where its untyped receiver came from
	CodegenCheck  bool   // RUGAROO_CODEGEN_CHECK: each conversion the final pass emits at an argument, return or ivar store, by cost (codegencheck.go)
	UntypedReport string // RUGAROO_UNTYPED_REPORT: the roots of untyped receivers ranked by dynamic-call sites, to stderr (1) or a file (untypedreport.go)
	SigOracle     string // RUGAROO_SIG_ORACLE: compile gems without signatures and report what each one says beside what was inferred (sigoracle.go)
	IntOverflow   string // RUGAROO_INT_OVERFLOW: raise (default), wrap or promote; the CLI's --int-overflow sets it (decision 372)
	RegexpCompile string // RUGAROO_REGEXP_COMPILE: lazy (default) or eager; the CLI's --regexp-compile sets it (decision 471)
	NilCheck      string // RUGAROO_NIL_CHECK: compile (default) or runtime; the CLI's --nil-check sets it (decision 393)
	UnionCheck    string // RUGAROO_UNION_CHECK: compile (default) or runtime; the CLI's --union-check sets it (decision 542)
	CGO           bool   // RUGAROO_CGO: Fiddle's backend is cgo, not purego; the CLI's --cgo sets it (decision 426)
	Compiler      string // RUGAROO_COMPILER: the Go compiler the output is for, gc (default) or tinygo; the CLI's -compiler sets it (decision 443)
	NoOutputCache bool   // RUGAROO_NO_OUTPUT_CACHE: compile even when the output cache holds this program's Go (decision 510)
	CacheMaxMB    string // RUGAROO_CACHE_MAX_MB: the output cache's size cap in MB (2048 by default; the inference cache gets a quarter)
	RBSCollection string // RUGAROO_RBS_COLLECTION: an `rbs collection install` directory to read gem signatures from (decision 457)
	StrbufAll     bool   // RUGAROO_STRBUF_ALL: every String user code appends to is a mutable String, the stress lane (decision 543)
	StrbufLoose   bool   // RUGAROO_STRBUF_LOOSE: every String user code makes to change is held untyped, the fallback's stress lane (decision 619)
	StrbufCheck   string // RUGAROO_STRBUF_CHECK: the mutable-String check report, to stderr (1) or a file (strcheck.go)
}

// why reports that untyped values' roots are tracked: for the warnings' text or for the report.
func (e envConfig) why() bool { return e.UntypedWhy || e.UntypedReport != "" }

func loadEnv() envConfig {
	set := func(name string) bool { return os.Getenv(name) != "" }
	return envConfig{
		NoWasmCache:   set("RUGAROO_NO_WASM_CACHE"),
		InferDebug:    set("RUGAROO_INFER_DEBUG"),
		ConstDebug:    set("RUGAROO_CONST_DEBUG"),
		Timing:        set("RUGAROO_TIMING"),
		ErrStack:      set("RUGAROO_ERR_STACK"),
		AllLibs:       set("RUGAROO_ALL_LIBS"),
		GemWarnings:   set("RUGAROO_GEM_WARNINGS"),
		PruneDebug:    set("RUGAROO_PRUNE_DEBUG"),
		Library:       set("RUGAROO_LIBRARY"),
		StableGems:    set("RUGAROO_STABLE_GEMS"),
		NoPrune:       set("RUGAROO_NO_PRUNE"),
		PruneWhy:      set("RUGAROO_PRUNE_WHY"),
		KeepGoing:     set("RUGAROO_KEEP_GOING"),
		DispatchDebug: os.Getenv("RUGAROO_DISPATCH_DEBUG"),
		NoFileReuse:   os.Getenv("RUGAROO_NO_FILE_REUSE") != "",
		InferGeneric:  os.Getenv("RUGAROO_INFER_GENERIC") != "",
		TreeCheck:     os.Getenv("RUGAROO_TREE_CHECK") != "",
		ArmDebug:      os.Getenv("RUGAROO_ARM_DEBUG") != "",
		GopoisonDump:  os.Getenv("RUGAROO_GOPOISON_DUMP"),
		DynCount:      set("RUGAROO_DYN_COUNT"),
		DynTypes:      os.Getenv("RUGAROO_DYN_COUNT") == "types",
		UntypedWhy:    set("RUGAROO_UNTYPED_WHY"),
		CodegenCheck:  set("RUGAROO_CODEGEN_CHECK"),
		UntypedReport: os.Getenv("RUGAROO_UNTYPED_REPORT"),
		SigOracle:     os.Getenv("RUGAROO_SIG_ORACLE"),
		IntOverflow:   os.Getenv("RUGAROO_INT_OVERFLOW"),
		RegexpCompile: os.Getenv("RUGAROO_REGEXP_COMPILE"),
		NilCheck:      os.Getenv("RUGAROO_NIL_CHECK"),
		UnionCheck:    os.Getenv("RUGAROO_UNION_CHECK"),
		CGO:           set("RUGAROO_CGO"),
		Compiler:      os.Getenv("RUGAROO_COMPILER"),
		RBSCollection: os.Getenv("RUGAROO_RBS_COLLECTION"),
		NoOutputCache: set("RUGAROO_NO_OUTPUT_CACHE"),
		CacheMaxMB:    os.Getenv("RUGAROO_CACHE_MAX_MB"),
		StrbufAll:     set("RUGAROO_STRBUF_ALL"),
		StrbufLoose:   set("RUGAROO_STRBUF_LOOSE"),
		StrbufCheck:   os.Getenv("RUGAROO_STRBUF_CHECK"),
	}
}

// diagnostic: a debugging setting that prints from inside the compile, which an output cache hit would not run.
func (e envConfig) diagnostic() bool {
	return e.InferDebug || e.ConstDebug || e.ErrStack || e.PruneDebug || e.PruneWhy || e.DispatchDebug != "" || e.TreeCheck || e.ArmDebug || e.GopoisonDump != "" || e.StrbufCheck != "" || os.Getenv("RUGAROO_UNSUPPORTED_STACK") != ""
}
