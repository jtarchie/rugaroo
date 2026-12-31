//go:build rugaroo_prelude

package prelude

import (
	"math/big"
	"strconv"
	"strings"
)

// rbObjToInt is what an object's to_int answers, rbObjToI to_i's, rbObjToF to_f's, rbObjToR to_r's and rbObjToC to_c's,
// found as rbCheckStr finds to_str; false when it has none. A program that defines no such method asks nothing (unaskedConvs).
func rbObjToInt(v any) (any, bool) {
	if r, ok := v.(interface{ DynToInt(...any) any }); ok {
		return rbUnbox(r.DynToInt()), true
	}
	got := rbMissingConv(v, "to_int")
	return got, got != nil
}

func rbObjToI(v any) (any, bool) {
	if r, ok := v.(interface{ DynToI(...any) any }); ok {
		return rbUnbox(r.DynToI()), true
	}
	got := rbMissingConv(v, "to_i")
	return got, got != nil
}

func rbObjToF(v any) (any, bool) {
	if r, ok := v.(interface{ DynToF(...any) any }); ok {
		return rbUnbox(r.DynToF()), true
	}
	got := rbMissingConv(v, "to_f")
	return got, got != nil
}

func rbObjToR(v any) (any, bool) {
	if r, ok := v.(interface{ DynToR(...any) any }); ok {
		return rbUnbox(r.DynToR()), true
	}
	got := rbMissingConv(v, "to_r")
	return got, got != nil
}

func rbObjToC(v any) (any, bool) {
	if r, ok := v.(interface{ DynToC(...any) any }); ok {
		return rbUnbox(r.DynToC()), true
	}
	got := rbMissingConv(v, "to_c")
	return got, got != nil
}

func rbNoObj(any) (any, bool) { return nil, false }

// rbCheckInt is MRI's rb_check_to_int: an Integer, or what to_int answers when that is one.
func rbCheckInt(v any) (Integer, bool) {
	switch x := rbUnbox(v).(type) {
	case Integer:
		return x, true
	case Float:
		return rbFloatToI(float64(x)), true
	case *Rational: // not ToI, which would keep every to_i
		return rbBigToInt(new(big.Int).Quo(x.v.Num(), x.v.Denom())), true
	case *BigDecimal:
		return x.ToI(), true
	case *Complex:
		return x.ToI(), true
	case nil:
		return 0, false
	}
	got, _ := rbObjToInt(v)
	i, ok := got.(Integer)
	return i, ok
}

// rbIntegerOf is Kernel#Integer of an object: its to_int, else the text its to_str answers, else its to_i.
func rbIntegerOf(v any) Integer {
	if i, ok := rbCheckInt(v); ok {
		return i
	}
	switch x := rbUnbox(v).(type) {
	case nil:
		panic(NewTypeError(Ref(String("can't convert nil into Integer"))))
	case String:
		return rbStrictInt(x, 0)
	case *Time:
		return x.ToI()
	}
	if s, ok := rbCheckStr(v); ok {
		return rbStrictInt(s, 0)
	}
	got, ok := rbObjToI(v)
	if !ok {
		panic(NewTypeError(Ref(String("can't convert " + rbConvName(v) + " into Integer"))))
	}
	if i, ok := got.(Integer); ok {
		return i
	}
	panic(rbConvGives(v, "Integer", "to_i", got))
}

// rbStrOf is rbCheckStr, for the prelude's Ruby files.
func rbStrOf(v any) (String, bool) {
	s, ok := rbCheckStr(v)
	return s, ok
}

// rbToInt is MRI's implicit conversion to an Integer.
func rbToInt(v any) Integer {
	if i, ok := rbCheckInt(v); ok {
		return i
	}
	v = rbUnbox(v)
	if v == nil {
		panic(NewTypeError(Ref(String("no implicit conversion from nil to integer"))))
	}
	if got, ok := rbObjToInt(v); ok {
		panic(rbConvGives(v, "Integer", "to_int", got))
	}
	panic(rbConvError(v, "Integer"))
}

// rbConvName is a value's class in "can't convert X into Y", or true and false themselves.
func rbConvName(v any) string {
	if b, ok := rbUnbox(v).(Boolean); ok {
		return strconv.FormatBool(bool(b))
	}
	return rbClassName(v)
}

// rbFloatOf is Kernel#Float of an object: a number's to_f, else its own.
func rbFloatOf(v any) Float {
	switch x := rbUnbox(v).(type) {
	case nil:
		panic(NewTypeError(Ref(String("can't convert nil into Float"))))
	case Integer:
		return Float(x)
	case Float:
		return x
	case String:
		return rbStrictFloat(x)
	case *Rational:
		return x.ToF()
	case *BigDecimal:
		return x.ToF()
	case *Complex:
		return x.ToF()
	case *Time:
		return x.ToF()
	}
	got, ok := rbObjToF(v)
	if !ok {
		panic(NewTypeError(Ref(String("can't convert " + rbConvName(v) + " into Float"))))
	}
	if f, ok := got.(Float); ok {
		return f
	}
	panic(rbConvGives(v, "Float", "to_f", got))
}

// rbFormatRat is %f of a Rational: its exact digits, a half rounded away from zero, as MRI prints them.
func rbFormatRat(spec string, r *Rational) string {
	flags := spec[1:]
	if k := strings.IndexFunc(flags, func(c rune) bool { return c >= '1' && c <= '9' || c == '.' }); k >= 0 {
		flags = flags[:k]
	}
	size, digits, hasPrec := strings.Cut(spec[1+len(flags):], ".")
	width, _ := strconv.Atoi(size)
	prec := 6
	if hasPrec {
		prec, _ = strconv.Atoi(digits)
	}
	num := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(prec)), nil)
	num.Mul(num, r.v.Num())
	if num.Sign() < 0 { // not Abs: the pruner keeps methods by name, and would keep every abs
		num.Neg(num)
	}
	num.Lsh(num, 1).Add(num, r.v.Denom())
	s := num.Quo(num, new(big.Int).Lsh(r.v.Denom(), 1)).String()
	if len(s) <= prec {
		s = strings.Repeat("0", prec+1-len(s)) + s
	}
	if prec > 0 {
		s = s[:len(s)-prec] + "." + s[len(s)-prec:]
	}
	sign := ""
	switch {
	case r.v.Sign() < 0:
		sign = "-"
	case strings.Contains(flags, "+"):
		sign = "+"
	case strings.Contains(flags, " "):
		sign = " "
	}
	pad := max(width-len(sign)-len(s), 0)
	switch {
	case strings.Contains(flags, "-"):
		return sign + s + strings.Repeat(" ", pad)
	case strings.Contains(flags, "0"):
		return sign + strings.Repeat("0", pad) + s
	}
	return strings.Repeat(" ", pad) + sign + s
}
