//go:build rugaroo_prelude

package prelude

import (
	"strconv"
	"strings"
	"unsafe"
)

// StrBuf is a Ruby String appended to through an alias: shared by pointer, as MRI shares its String (decision 543).
type StrBuf struct {
	b      []byte
	frozen bool
}

// strBufFrozen is the out-of-line FrozenError path, so app stays inlinable.
//
//go:noinline
func strBufFrozen(x *StrBuf) { rbFrozenErr(x.str()) }

// str snapshots the bytes: appends only write past len (decision 332), so the snapshot never changes.
func (x *StrBuf) str() String {
	return String(unsafe.String(unsafe.SliceData(x.b), len(x.b))) //nolint:gosec // append-only buffer
}

func (x *StrBuf) app(t String) *StrBuf {
	if x.frozen {
		strBufFrozen(x)
	}
	x.b = append(x.b, t...)
	return x
}

// appInt is `s << 65`: MRI's codepoint append.
func (x *StrBuf) appInt(i Integer) *StrBuf {
	if x.frozen {
		strBufFrozen(x)
	}
	x.b = append(x.b, rbUTF8Chr(i)...)
	return x
}

// replace installs t's bytes with no spare capacity, so the next append copies and no snapshot's bytes are written.
func (x *StrBuf) replace(t String) *StrBuf {
	if x.frozen {
		strBufFrozen(x)
	}
	x.b = unsafe.Slice(unsafe.StringData(string(t)), len(t))[:len(t):len(t)] //nolint:gosec // read-only until an append copies it
	return x
}

// bang is a bang method that answers nil when nothing changed (`upcase!`): MRI's frozen check comes first either way.
func (x *StrBuf) bang(t String) *StrBuf {
	if x.frozen {
		strBufFrozen(x)
	}
	if t == x.str() {
		return nil
	}
	return x.replace(t)
}

// clear drops the buffer where truncating it would let an append write over a snapshot's bytes.
func (x *StrBuf) clear() *StrBuf {
	if x.frozen {
		strBufFrozen(x)
	}
	x.b = nil
	return x
}

func (x *StrBuf) freeze() *StrBuf { x.frozen = true; return x }

// rbStrBuf is a new mutable String holding a copy of s.
func rbStrBuf(s String) *StrBuf { return &StrBuf{b: []byte(s)} }

// setbyte is String#setbyte in place.
func (x *StrBuf) setbyte(args ...any) any {
	rbArity(len(args), 2, 2)
	i, b := int(rbAs[Integer](args[0], "Integer")), rbAs[Integer](args[1], "Integer")
	if x.frozen {
		strBufFrozen(x)
	}
	n := len(x.b)
	if i < -n || i >= n {
		panic(NewIndexError(Ref(String("index " + strconv.Itoa(i) + " out of string"))))
	}
	if i < 0 {
		i += n
	}
	s := []byte(string(x.str()))
	s[i] = byte(b)
	x.replace(String(s))
	return args[1]
}

// rbStrShare is a new String an untyped call made, held as a mutable one; anything else is itself (decision 619).
func rbStrShare(v any) any {
	if s, ok := v.(String); ok {
		return rbStrBuf(s)
	}
	return v
}

// rbStrBufView is a mutable String over s's own bytes, for a place no append reaches: cap is len, so an append would copy.
func rbStrBufView(s String) *StrBuf {
	return &StrBuf{b: unsafe.Slice(unsafe.StringData(string(s)), len(s))[:len(s):len(s)], frozen: rbStrFrozen(string(s), false)} //nolint:gosec // never written
}

// rbStrBufOpt is a nil-able mutable String's snapshot, or nil.
func rbStrBufOpt(x *StrBuf) *String {
	if x == nil {
		return nil
	}
	s := x.str()
	return &s
}

// uplus is `+s`: s itself, or an unfrozen copy of a frozen one.
func (x *StrBuf) uplus() *StrBuf {
	if x.frozen {
		return rbStrBuf(x.str())
	}
	return x
}

// insert is `s.insert(i, t)`: a negative i counts from the end and puts t after that character.
func (x *StrBuf) insert(args ...any) *StrBuf {
	rbArity(len(args), 2, 2)
	r := []rune(string(x.str()))
	at, n := int(rbAs[Integer](args[0], rbCount)), len(r)
	i := at
	if i < 0 {
		i += n + 1
	}
	if i < 0 || i > n {
		panic(NewIndexError(Ref(String("index " + strconv.Itoa(at) + " out of string"))))
	}
	return x.replace(String(string(r[:i])) + rbAs[String](args[1], "String") + String(string(r[i:])))
}

func (x *StrBuf) prepend(args ...any) *StrBuf {
	s := String("")
	for _, a := range args {
		s += rbAs[String](a, "String")
	}
	return x.replace(s + x.str())
}

// copyOf is `s.dup`, or `s.clone` when the copy keeps s's frozen state.
func (x *StrBuf) copyOf(frozen bool) *StrBuf {
	d := rbStrBuf(x.str())
	d.frozen = frozen
	return d
}

// cloneStr is `s.clone` as a plain String, frozen when s is.
func (x *StrBuf) cloneStr() String {
	s := rbStrClone(x.str())
	if x.frozen {
		rbStrFrozen(string(s), true)
	}
	return s
}

// rbNever is equal? between a mutable String and anything else: a plain String is never the same object.
func rbNever(_ *StrBuf, _ any) Boolean { return false }

// rbStrBufID is a mutable String's object_id: its address, which a pointer keeps for the object's life.
func rbStrBufID(x *StrBuf) Integer {
	return Integer(uintptr(unsafe.Pointer(x)) >> 3) //nolint:gosec // an id, never dereferenced
}

// rbStrBufNN is a nil-able mutable String as a call's receiver: MRI's NoMethodError on nil.
func rbStrBufNN(x *StrBuf, name string) *StrBuf {
	if x == nil {
		panic(rbNoMethod(name, nil, false))
	}
	return x
}

// rbUTF8Chr is the character `s << i` appends to a UTF-8 String, with MRI's RangeErrors.
func rbUTF8Chr(i Integer) String {
	switch {
	case i < 0 || i > 0x10FFFF:
		panic(NewRangeError(Ref(Integer.ToS(i) + " out of char range")))
	case i >= 0xD800 && i < 0xE000:
		panic(NewRangeError(Ref(String("invalid codepoint 0x" + strings.ToUpper(strconv.FormatInt(int64(i), 16)) + " in UTF-8"))))
	}
	return String(string(rune(i)))
}

// rbAppendArg is the untyped argument of `s << x`: a String, a mutable String's bytes, an Integer's codepoint, to_str, else MRI's TypeError.
func rbAppendArg(a any) String {
	switch v := rbUnbox(a).(type) {
	case Integer:
		return rbUTF8Chr(v)
	case String:
		return v
	case I_ToStr: // a program's object with to_str, as MRI's implicit conversion
		return v.ToStr()
	}
	switch v := a.(type) { // a single-type case: dropped from programs without mutable Strings
	case *StrBuf:
		return v.str()
	}
	return rbAs[String](a, "String")
}

// rbStrBufAny is a mutable String ivar as Kernel#inspect reads it: its bytes now, or nil before it is assigned.
func rbStrBufAny(x *StrBuf) any {
	if x == nil {
		return nil
	}
	return x.str()
}
