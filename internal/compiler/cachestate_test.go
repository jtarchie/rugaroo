package compiler

import (
	"encoding/json"
	"reflect"
	"testing"
)

// notCached are the fields a final pass has beside solveState and passState, each with why a cache entry can leave it out
// (decision 634). A new field of inference or options goes in one of those structs, or here with its reason.
var notCached = map[string]string{
	"inference.callRecv":    "kept as RecvAt: its keys are this process's nodes",
	"inference.recvKey":     "kept as RecvAt",
	"inference.recvUsed":    "kept as RecvAt",
	"inference.recvMiss":    "decides whether an entry is written",
	"inference.recvBad":     "decides whether an entry is written",
	"inference.seen":        "a diagnostic",
	"inference.why":         "a diagnostic",
	"inference.procAlias":   "read by solving passes only",
	"inference.fresh":       "read after a pass that failed",
	"inference.mixable":     "read after a pass that failed",
	"inference.unfit":       "read after a pass that failed",
	"inference.graphUnions": "read between solves",
	"inference.graphShapes": "read between solves",

	"options.final":         "what is stored",
	"options.infer":         "its solveState is stored",
	"options.files":         "the parsed inputs",
	"options.round":         "off in a final pass",
	"options.graphCheck":    "off in a final pass",
	"options.floatWidened":  "out",
	"options.sharedUsed":    "out",
	"options.iterUsed":      "out",
	"options.nilStopped":    "out",
	"options.blocksAsked":   "out",
	"options.openUsed":      "out",
	"options.openVetoed":    "out",
	"options.keepTypings":   "off in the program kept",
	"options.nilDeferred":   "out",
	"options.purego":        "in the entry's name",
	"options.skipTests":     "in the entry's name",
	"options.loadPath":      "in the entry's name",
	"options.gemDirs":       "in the entry's name",
	"options.allLibs":       "in the entry's name",
	"options.mainLast":      "in the entry's name",
	"options.noPrune":       "in the entry's name",
	"options.env":           "in the entry's name",
	"options.pruneGems":     "in the entry's name",
	"options.gemSigs":       "part of the compiler, whose hash is in the entry's name",
	"options.seed":          "a compile with one uses no cache",
	"options.autoloaded":    "in the manifest (bootHash)",
	"options.boot":          "in the manifest (bootHash)",
	"options.bootRaw":       "in the manifest (bootHash)",
	"options.unstable":      "in the manifest",
	"options.branchReads":   "in the manifest",
	"options.inputs":        "in the manifest",
	"options.disk":          "in the manifest (decision 633)",
	"options.skipped":       "out",
	"options.warnings":      "out",
	"options.goFuncs":       "out",
	"options.whyReport":     "out",
	"options.post":          "runs after either",
	"options.refineIn":      "stored beside them",
	"options.refineOut":     "stored beside them",
	"options.instAt":        "an error message's",
	"options.instRestarts":  "a diagnostic",
	"options.testHook":      "tests only",
	"options.testEager":     "tests only",
	"options.genCount":      "tests only",
	"options.genLimit":      "tests only",
	"options.dynEvery":      "stored as passState.DynEvery",
	"options.binNodes":      "out: a hit's own pass finds them again",
	"options.flowWarnings":  "as binNodes",
	"options.encPlan":       "as binNodes",
	"options.encAsks":       "as binNodes",
	"options.encAsksIn":     "as binMarked",
	"options.encMarked":     "as binMarked",
	"options.binMarked":     "set for the pass after either (compileBin)",
	"options.strSeeds":      "an entry is written only as strStart leaves it (strPlain)",
	"options.strGem":        "as strSeeds",
	"options.strCopy":       "as strSeeds",
	"options.strLoose":      "as strSeeds",
	"options.strSites":      "as strSeeds",
	"options.strEdits":      "out",
	"options.strSoft":       "as strSeeds",
	"options.strSeen":       "out",
	"options.strCollecting": "off but in a mutable-String retry",
	"options.strDoomed":     "out",
}

// TestCacheState: every field a final pass could read is stored whole or says why not, and what is stored comes back.
func TestCacheState(t *testing.T) {
	named := map[string]bool{}
	for _, v := range []any{inference{}, options{}} {
		typ := reflect.TypeOf(v)
		for i := range typ.NumField() {
			f := typ.Field(i)
			name := typ.Name() + "." + f.Name
			named[name] = true
			if !f.Anonymous && notCached[name] == "" {
				t.Errorf("%s is not stored: if a final pass reads it, put it in solveState or passState, else say why in notCached", name)
			}
		}
	}
	for name := range notCached {
		if !named[name] {
			t.Errorf("notCached has %s, which is gone", name)
		}
	}
	f := inferCacheFile{}
	fill(t, reflect.ValueOf(&f.Solve).Elem(), "solveState")
	fill(t, reflect.ValueOf(&f.Pass).Elem(), "passState")
	for _, typ := range []any{&TFunc{}, &TTuple{}, &TOpt{}, &TUnion{}, &TVar{}, &TAny{}} { // a type's own marks too
		v := reflect.ValueOf(typ).Elem()
		fill(t, v, v.Type().Name())
		f.Solve.Types[pendingKey(v.Type().Name())] = v.Interface().(Type) //nolint:forcetypeassert // each is one
	}
	data, err := json.Marshal(f) //nolint:musttag // as writeInferCache does
	if err != nil {
		t.Fatal(err)
	}
	var got inferCacheFile
	err = json.Unmarshal(data, &got) //nolint:musttag // as readInferCache does
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(f.Solve, got.Solve) || !reflect.DeepEqual(f.Pass, got.Pass) {
		t.Errorf("stored\n%+v\n%+v\ncame back\n%+v\n%+v", f.Solve, f.Pass, got.Solve, got.Pass)
	}
}

// fill sets every field of the struct v to something that is not its zero value.
func fill(t *testing.T, v reflect.Value, name string) {
	t.Helper()
	typeOf := reflect.TypeFor[Type]()
	some := reflect.ValueOf(TOpt{Elem: TTuple{Elems: []Type{TNil{}, TAny{Unknown: true}, TAny{}, TVoid{}, TVar{Name: "X"}}}})
	for i := range v.NumField() {
		f := v.Field(i)
		switch {
		case !f.CanSet():
			t.Errorf("%s.%s is not exported, so JSON drops it", name, v.Type().Field(i).Name)
		case f.Type() == typeOf:
			f.Set(some)
		case f.Kind() == reflect.Bool:
			f.SetBool(true)
		case f.CanInt():
			f.SetInt(1)
		case f.CanUint():
			f.SetUint(1)
		case f.Kind() == reflect.String:
			f.SetString("k")
		case f.Kind() == reflect.Struct:
			fill(t, f, name+"."+v.Type().Field(i).Name)
		case f.Kind() == reflect.Slice && f.Type().Elem() == typeOf:
			f.Set(reflect.Append(f, some))
		case f.Kind() == reflect.Slice && f.Type().Elem().Kind() == reflect.String:
			f.Set(reflect.Append(f, reflect.ValueOf("k").Convert(f.Type().Elem())))
		case f.Kind() == reflect.Map:
			f.Set(reflect.MakeMap(f.Type()))
			val := reflect.New(f.Type().Elem()).Elem()
			switch {
			case val.Type() == typeOf:
				val.Set(some)
			case val.Kind() == reflect.Bool:
				val.SetBool(true)
			case val.Kind() == reflect.String:
				val.SetString("v")
			default:
				t.Fatalf("%s.%s: fill does not know a map of %s", name, v.Type().Field(i).Name, val.Type())
			}
			f.SetMapIndex(reflect.ValueOf("k").Convert(f.Type().Key()), val)
		default:
			t.Fatalf("%s.%s: fill does not know a %s", name, v.Type().Field(i).Name, f.Type())
		}
	}
}
