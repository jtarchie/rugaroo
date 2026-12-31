package compiler

import (
	"go/ast"
	"go/types"
	"math/bits"
	"slices"
	"strings"
)

// This file is the pruner's reading of a selector (decision 49): `x.Load()` on an atomic.Pointer, or with no argument,
// is no call of Marshal's `Load(source any) any`, so it does not keep it. Whether a method stays callable depends on
// nothing but its name and its signature, so an interface's method and every implementation get one answer, and a method
// dropped wrongly could only be a Go build error. What a run-time test could see (does this value have the method?)
// stays decided by name alone: names an interface literal asserts (asserted) or an unmarked named interface declares
// (sharedName), and what a std interface may ask for (stdShaped).

// unknownArgs is the argument count of a selection that does not tell: a method value, `f(g())`.
const unknownArgs = -1

// maxArgs is the largest argument count callArgs tells from others.
const maxArgs = 62

// selection is a selected name with the argument counts it may pass, a bit each.
type selection struct {
	name string
	args uint64
}

// argBits is the counts a call passing n arguments through x may mean: when x may be a type, `T.Load(v, src)` passes
// the receiver first.
func (p *pruner) argBits(x ast.Expr, n int) uint64 {
	switch {
	case n == unknownArgs || n > maxArgs:
		return ^uint64(0)
	case n > 0 && p.maybeType(x):
		return 1<<n | 1<<(n-1)
	}
	return 1 << n
}

// maybeType reports whether e, the operand of a selector, may be a type rather than a value.
func (p *pruner) maybeType(e ast.Expr) bool {
	switch e := e.(type) {
	case *ast.Ident:
		if e.Obj != nil {
			return e.Obj.Kind == ast.Typ
		}
		return len(p.byName[e.Name]) == 0 || slices.ContainsFunc(p.byName[e.Name], isTypeSpec)
	case *ast.ParenExpr:
		return p.maybeType(e.X)
	case *ast.StarExpr:
		return p.maybeType(e.X)
	case *ast.IndexExpr:
		return p.maybeType(e.X)
	case *ast.IndexListExpr:
		return p.maybeType(e.X)
	case *ast.SelectorExpr, *ast.CallExpr, *ast.TypeAssertExpr, *ast.CompositeLit, *ast.BasicLit, *ast.BinaryExpr, *ast.UnaryExpr, *ast.SliceExpr, *ast.FuncLit:
		return false // a selector may be a std package's type, whose methods are none of ours
	}
	return true
}

func isTypeSpec(n ast.Node) bool { _, ok := n.(*ast.TypeSpec); return ok }

// noteCall records how many arguments x passes, for the visit of its selector.
func (p *pruner) noteCall(x *ast.CallExpr) {
	sel, ok := ast.Unparen(x.Fun).(*ast.SelectorExpr)
	if !ok {
		return
	}
	n := len(x.Args) // a spread `f(a, xs...)` too: its method is variadic, with as many parameters as arguments here
	if n == 1 {
		if _, ok := ast.Unparen(x.Args[0]).(*ast.CallExpr); ok { // f(g()) may pass g's several results
			n = unknownArgs
		}
	}
	p.argsOf[sel] = n
}

// selectMethod records x's selection of a method on every class. One on a value of a std type counts for its name only;
// one on a field waits for settleFields, since only the kept structs say what a field of the name holds.
func (p *pruner) selectMethod(x *ast.SelectorExpr) {
	p.methodNames[x.Sel.Name] = true
	n, called := p.argsOf[x]
	if !called { // a method value
		n = unknownArgs
	}
	on := ast.Unparen(x.X)
	if s, ok := on.(*ast.StarExpr); ok { // (*p).Load(), (*big.Int).Sub
		on = ast.Unparen(s.X)
	}
	if p.isStdConcrete(on) || p.isStdConcrete(p.declType(on)) {
		return
	}
	s := selection{x.Sel.Name, p.argBits(x.X, n)}
	if f, ok := on.(*ast.SelectorExpr); ok {
		p.fieldCalls[f.Sel.Name] = append(p.fieldCalls[f.Sel.Name], s)
		return
	}
	p.callArgs[s.name] |= s.args
}

// noteFields records what a kept struct's fields hold; an embedded one is named as its type.
func (p *pruner) noteFields(st *ast.StructType) {
	for _, fl := range st.Fields.List {
		std := p.isStdConcrete(fl.Type) || p.methodless(fl.Type)
		names := make([]string, 0, max(len(fl.Names), 1))
		for _, n := range fl.Names {
			names = append(names, n.Name)
		}
		if len(names) == 0 {
			names = append(names, embeddedName(fl.Type))
		}
		for _, n := range names {
			was, seen := p.stdField[n]
			p.stdField[n] = std && (was || !seen)
		}
	}
}

// embeddedName is the name of an embedded field of type t: `*sync.Mutex` is Mutex, `*Box[E]` is Box.
func embeddedName(t ast.Expr) string {
	if n := recvName(t); n != "" {
		return n
	}
	if s, ok := t.(*ast.StarExpr); ok {
		t = s.X
	}
	if x, _ := typeArgs(t); x != nil {
		t = x
	}
	if s, ok := t.(*ast.SelectorExpr); ok {
		return s.Sel.Name
	}
	return ""
}

// settleFields counts what kept code selected on fields, but for those every kept struct declares with a std type. run
// calls it once nothing else is left to visit, so the answer does not depend on the order kept code was visited in.
// It reports whether anything was counted.
func (p *pruner) settleFields() bool {
	counted := false
	for f, calls := range p.fieldCalls {
		if p.stdField[f] {
			continue // a later struct's field of the name may still hold another type; one no struct declares (a std struct's) counts
		}
		for _, s := range calls {
			if p.callArgs[s.name]|s.args != p.callArgs[s.name] {
				p.callArgs[s.name] |= s.args
				counted = true
			}
		}
		delete(p.fieldCalls, f)
	}
	return counted
}

// methodless: a value of type t has no methods, so a selector on a field of the name is on another struct's.
func (p *pruner) methodless(t ast.Expr) bool {
	switch t := t.(type) {
	case *ast.FuncType, *ast.MapType, *ast.ArrayType, *ast.ChanType:
		return true
	case *ast.Ident:
		return t.Obj == nil && len(p.byName[t.Name]) == 0 && types.Universe.Lookup(t.Name) != nil && t.Name != "any" && t.Name != "error"
	}
	return false
}

// stdConcrete are the std packages whose types are concrete: a value of one is never a Ruby object, so its methods
// (`Load`, `Store`, `Wait`) are none of ours. An interface (io.Reader) can hold one; the only interface these packages
// export, sync.Locker, declares nothing but names stdMethodNames always keeps.
var stdConcrete = map[string]bool{"atomic": true, "sync": true, "time": true, "big": true}

// isStdConcrete: t is a stdConcrete package's type, a pointer to one, or an instance of one (atomic.Pointer[T]).
func (p *pruner) isStdConcrete(t ast.Expr) bool {
	switch t := t.(type) {
	case *ast.ParenExpr:
		return p.isStdConcrete(t.X)
	case *ast.StarExpr:
		return p.isStdConcrete(t.X)
	case *ast.IndexExpr:
		return p.isStdConcrete(t.X)
	case *ast.SelectorExpr:
		id, ok := t.X.(*ast.Ident)
		return ok && id.Obj == nil && stdConcrete[id.Name] && len(p.byName[id.Name]) == 0
	}
	return false
}

// callable reports whether kept code selects name in a way a method of type ft can answer: some call passes as many
// arguments as it takes, or a std interface may be what calls it.
func (p *pruner) callable(name string, ft *ast.FuncType) bool {
	if !p.methodNames[name] {
		return false
	}
	args, n := p.callArgs[name], ft.Params.NumFields()
	if n > maxArgs || p.stdShaped(name, ft) {
		return true
	}
	if n > 0 {
		if _, ok := ft.Params.List[len(ft.Params.List)-1].Type.(*ast.Ellipsis); ok {
			return bits.Len64(args) >= n // n-1 arguments or more
		}
	}
	return args&(1<<n) != 0
}

// fieldCallable is callable for a named interface's method.
func (p *pruner) fieldCallable(m *ast.Field) bool {
	ft, ok := m.Type.(*ast.FuncType)
	return !ok || p.callable(m.Names[0].Name, ft)
}

// stdShaped: a std interface may declare a method of this name and signature, which then can be called, or looked for
// at run time (http.Flusher, io.WriterTo), without a selector here. A signature naming a type of ours is no std one.
func (p *pruner) stdShaped(name string, ft *ast.FuncType) bool {
	if !stdInterfaceMethods[name] {
		return false
	}
	ours := false
	ast.Inspect(ft, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.SelectorExpr:
			return false
		case *ast.Field: // not its names
			ast.Inspect(n.Type, func(t ast.Node) bool {
				switch t := t.(type) {
				case *ast.SelectorExpr:
					return false
				case *ast.Ident:
					for _, d := range p.byName[t.Name] {
						ts, ok := d.(*ast.TypeSpec)
						ours = ours || ok && !ts.Assign.IsValid() // an alias may be of a std type
					}
				}
				return !ours
			})
			return false
		}
		return !ours
	})
	return !ours
}

// sharedName: a named interface that no `_Foo` marker decides (decision 89) declares name, so a type assertion to it
// asks for the method itself. Every type selected code could have meant keeps it, at least as a stub: dropping it from
// the type, or from the interface, would change the answer.
func (p *pruner) sharedName(name string) bool {
	return p.methodNames[name] && slices.ContainsFunc(p.declaredBy[name], func(iface string) bool {
		return !p.marked(iface)
	})
}

// marked: iface declares the marker of its own class. Only that class, its descendants and what includes it carry the
// marker, and the compiler gives each of them every method of the interface.
func (p *pruner) marked(iface string) bool {
	cls, ok := strings.CutSuffix(iface, "I")
	return ok && slices.Contains(p.declaredBy["_"+cls], iface) && p.identity("_"+cls)
}

// stdInterfaceMethods are the exported methods some interface declares in the std packages (and x/text) generated code
// uses, and in what those import (TestStdInterfaceMethods).
var stdInterfaceMethods = func() map[string]bool {
	out := map[string]bool{}
	for _, n := range strings.Fields(stdInterfaceMethodNames) {
		out[n] = true
	}
	return out
}()

const stdInterfaceMethodNames = `
	Accept Add Addr AdjustStream AfterFunc Align AppendBinary AppendStackPointer AppendText AppendUint16 AppendUint32 AppendUint64 As AssignableTo
	Available BaseLanguages Bits BlockSize Bytes BytesX CanSeq CanSeq2 CancelRequest ChanDir Chdir Clone Close CloseConn CloseIdleConnections CloseNotify
	CloseStream CloseWrite Comparable ConnFromContext ConnState ConnectionState ConstantTimeSum Control ConvertibleTo Cookies CryptBlocks Curve Deadline
	Decapsulate Decrypt DeriveKeyPair DialClientConn DialFromContext DisableClientPriority DisableCompression DisableKeepAlives DoKeepAlives Done Double
	ECDH Elem EnableFullDuplex Encapsulate Encapsulator Encode Encrypt Equal Err ErrorLog ExpectContinueTimeout ExperimentalSupportFormatTag
	ExternalRoundTrip F Family Field FieldAlign FieldByIndex FieldByName FieldByNameFunc Fields Flag Flush FlushError Format Framer GenerateKey Get Getenv
	Glob GoString HTTP2Config HandshakeContext Hash HashFunc Header HeaderBlockFragment HeaderEncoder HeadersEnded Hijack ID IdleConnTimeout IdleTimeout
	Implements In InFlight Info Ins Int63 Is IsDir IsHTTP2NoCachedConnError IsOnCurve IsRoot IsVariadic IsZero JSONOptions KEM Key Kind Len Less LocalAddr
	Lock Lstat M Marshal MarshalBinary MarshalJSON MarshalJSONTo MarshalText Match MaxHeaderBytes MaxHeaderListSize MaxHeaderValueCount
	MaxResponseHeaderBytes Method MethodByName Methods ModTime Mode Name Network NewCBCDecrypter NewCBCEncrypter NewCTR NewClientConn NewDecoder
	NewEncoder NewGCM NewPrivateKey NewPublicKey NonceSize NumField NumIn NumMethod NumOut Open OpenStream Options Out Outs OverflowComplex OverflowFloat
	OverflowInt OverflowUint Overhead Params Parent Ping PkgPath PollFD Pop Precision Public PublicKey Push Put PutUint16 PutUint32 PutUint64 Read ReadAt
	ReadByte ReadDir ReadFile ReadFrom ReadLink ReadRune ReadTimeout Readdir Regions Registered Release RemoteAddr Replace Replacement Reserve Reset
	ResponseHeaderTimeout RoundTrip RoundTripErr RuntimeError ScalarBaseMult ScalarMult Scan Scripts Seal Seed Seek SendPingTimeout ServeConnFunc
	ServeHTTP SetBytes SetCookies SetDeadline SetIV SetReadDeadline SetWriteDeadline Sign SignMessage Signal Size SkipSpace Span StackPointer Stat
	StreamEnded String Sub Subtag Sum Sum32 Sum64 Swap Sys SyscallConn Tags Temporary Timeout Token Transform Type Uint16 Uint32 Uint64 Unlock Unmarshal
	UnmarshalBinary UnmarshalCompressed UnmarshalJSON UnmarshalJSONFrom UnmarshalText UnreadByte UnreadRune Unwrap Value Width Write WriteAt WriteByte
	WriteHeader WriteString WriteTimeout WriteTo XORKeyStream
`
