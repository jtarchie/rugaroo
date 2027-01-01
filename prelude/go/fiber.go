//go:build rugaroo_prelude

// Package prelude is concatenated verbatim into the output (loadPreludeGo). `go vet -tags rugaroo_prelude ./prelude/go` type-checks it against generated stubs for the types generated code declares (0_stubs.go, decision 154).
package prelude

import (
	"iter"
	"sync"
)

type rbFiberState int

const (
	rbFiberCreated rbFiberState = iota
	rbFiberResumed
	rbFiberSuspended
	rbFiberDead
)

func (s rbFiberState) String() string {
	return [...]string{"created", "resumed", "suspended", "terminated"}[s]
}

var (
	rbFiberOf    sync.Map // goroutine id → the *Fiber it runs, for catch/throw's tag list (decision 104)
	rbRootFibers sync.Map // *Thread → its root *Fiber
)

// rbCurrentFiber is the fiber this goroutine runs (its tag's, decision 403), else the running thread's root fiber.
func rbCurrentFiber() *Fiber {
	if t := (*rbGoTag)(rbGetGoTag()); t != nil && t.fiber != nil {
		return t.fiber
	}
	t := rbCurrentThread()
	if f, ok := rbRootFibers.Load(t); ok { // LoadOrStore's argument would be a new Fiber on every call (decision 488)
		return f.(*Fiber)
	}
	f, _ := rbRootFibers.LoadOrStore(t, &Fiber{state: rbFiberResumed, blocking: true}) // a thread's root fiber is blocking, as MRI's
	return f.(*Fiber)
}

// rbFiberPack is a value list as Ruby passes it between fibers: none is nil, one is itself, more an Array.
func rbFiberPack(vals []any) any {
	switch len(vals) {
	case 0:
		return nil
	case 1:
		return vals[0]
	}
	return &Array[any]{s: vals}
}

// resume hands control to f until it yields or ends; its exception re-raises here. The checks and messages are MRI's.
// The body runs as a coroutine (iter.Pull, decision 403): resume is one next() call, Fiber.yield one yield() call,
// so the switch is a coroutine handoff, not a goroutine wake through channels.
func (f *Fiber) resume(args []any) any {
	cur := rbCurrentFiber()
	switch {
	case f == cur:
		panic(NewFiberError(Ref(String("attempt to resume the current fiber"))))
	case f.state == rbFiberDead:
		panic(NewFiberError(Ref(String("attempt to resume a terminated fiber"))))
	case f.state == rbFiberResumed:
		panic(NewFiberError(Ref(String("attempt to resume a resuming fiber"))))
	}
	if f.state == rbFiberCreated {
		f.thread = rbCurrentThread()
		parent := rbGoID()
		rbSpawned.Store(true)
		f.next, f.stop = iter.Pull(func(yield func(any) bool) { f.run(parent, yield) })
	}
	f.state = rbFiberResumed
	f.arg = rbFiberPack(args)
	held := f.thread.errinfo.Load()
	if held != f.errinfo {
		f.thread.errinfo.Store(f.errinfo) // $! is the fiber's own: one that yields inside a rescue keeps it (decision 103)
	}
	v, ok := f.next()
	if f.errinfo = f.thread.errinfo.Load(); held != f.errinfo {
		f.thread.errinfo.Store(held)
	}
	if !ok {
		f.state = rbFiberDead
		f.stop()
		if err := f.err; err != nil {
			f.err = nil
			panic(err)
		}
		return f.val
	}
	f.state = rbFiberSuspended
	return v
}

// run is the fiber's body on its coroutine's goroutine, which belongs to the thread and ractor of the goroutine that
// first resumed it. The block's value or exception is kept for the resume that sees the coroutine end.
func (f *Fiber) run(parent int64, yield func(any) bool) {
	id := rbTagGoroutineFiber(f)
	defer rbUntagGoroutine()
	rbFiberOf.Store(id, f)
	defer rbFiberOf.Delete(id)
	if t, ok := rbThreadOf.Load(parent); ok {
		rbThreadOf.Store(id, t)
		defer rbThreadOf.Delete(id)
	}
	if r, ok := rbRactorOf.Load(parent); ok {
		rbRactorOf.Store(id, r)
		defer rbRactorOf.Delete(id)
	}
	defer func() {
		if r := recover(); r != nil {
			f.err = rbWrapPanic(rbCaptureBacktrace(r))
		}
	}()
	f.yield = yield
	f.val = f.blk(f.arg)
}

// rbFiberYield is Fiber.yield: hand vals to the resumer and wait for the next resume's arguments.
func rbFiberYield(vals []any) any {
	t := (*rbGoTag)(rbGetGoTag())
	if t == nil || t.fiber == nil {
		panic(NewFiberError(Ref(String("attempt to yield on a not resumed fiber"))))
	}
	f := t.fiber
	f.yield(rbFiberPack(vals))
	return f.arg
}

// rbFiberStorageArg is a storage Hash for Fiber.new(storage:) or Fiber#storage=: nil, or a copy of an unfrozen Hash
// with Symbol keys (MRI's TypeError and FrozenError otherwise).
func rbFiberStorageArg(v any) *Hash[Symbol, any] {
	if v == nil {
		return nil
	}
	if _, ok := v.(Hash_Any); !ok {
		panic(NewTypeError(Ref(String("storage must be a hash"))))
	}
	if rbIsFrozen(v) {
		panic(NewFrozenError(Ref(String("storage must not be frozen"))))
	}
	h, ok := (*Hash[Symbol, any])(nil).rbFrom(v)
	if !ok { // ponytail: MRI names the first non-Symbol key's class; the pairs are not walked again for it
		panic(NewTypeError(Ref(String("wrong argument type Object (expected Symbol)"))))
	}
	return h
}

// rbFiberOwnStorage raises MRI's ArgumentError when f is not the running fiber.
func rbFiberOwnStorage(f *Fiber) {
	if f != rbCurrentFiber() {
		panic(NewArgumentError(Ref(String("Fiber storage can only be accessed from the Fiber it belongs to"))))
	}
}

// rbFiberKey is a Fiber[] key: a Symbol, or a String as its Symbol.
func rbFiberKey(k any) Symbol {
	switch x := rbUnbox(k).(type) {
	case Symbol:
		return x
	case String:
		return Symbol(x)
	}
	panic(NewTypeError(Ref(rbInspect(k) + " is not a symbol nor a string")))
}
