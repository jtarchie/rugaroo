//go:build rugaroo_prelude

package prelude

import "strings"

// rbCheckStr is v's to_str (MRI's rb_check_string_type), private too, or what its method_missing answers for it; an object
// without one is no String. Unlike MRI, a class's own respond_to? is not asked first (decision 420).
func rbCheckStr(v any) (String, bool) {
	var got any
	if r, ok := v.(interface{ DynToStr(...any) any }); ok {
		got = r.DynToStr()
	} else if r, ok := v.(interface{ _DynToStr(...any) any }); ok {
		got = r._DynToStr()
	} else {
		got = rbMissingConv(v, "to_str")
	}
	if got = rbUnbox(got); got == nil {
		return "", false
	}
	if s, ok := rbHeldAs[String](got); ok {
		return s, true
	}
	panic(rbConvGives(v, "String", "to_str", got))
}

// rbCheckAry is v's to_ary (MRI's rb_check_array_type), found as rbCheckStr finds to_str.
func rbCheckAry(v any) (*Array[any], bool) {
	var got any
	if r, ok := v.(interface{ DynToAry(...any) any }); ok {
		got = r.DynToAry()
	} else if r, ok := v.(interface{ _DynToAry(...any) any }); ok {
		got = r._DynToAry()
	} else {
		got = rbMissingConv(v, "to_ary")
	}
	if got = rbUnbox(got); got == nil {
		return nil, false
	}
	if a, ok := got.(Array_Any); ok {
		return a._ToAny(), true
	}
	panic(rbConvGives(v, "Array", "to_ary", got))
}

// rbPathText is the text of an object given to File.join: its to_path or to_str.
func rbPathText(v any) (String, bool) {
	s, ok := rbImplicitConv[String](v)
	return s, ok
}

// rbNoStr and rbNoAry are what rbCheckStr and rbCheckAry are compiled to in a program that defines no such method (unaskedConvs).
func rbNoStr() (String, bool) { return "", false }

func rbNoAry() (*Array[any], bool) { return nil, false }

func rbConvGives(v any, want, name string, got any) any {
	c := rbClassName(v)
	return NewTypeError(Ref(String("can't convert " + c + " to " + want + " (" + c + "#" + name + " gives " + rbClassName(got) + ")")))
}

// rbMissingConv is what v's method_missing answers for name; nil when it has none, or raises NoMethodError.
func rbMissingConv(v any, name string) (got any) {
	r, ok := v.(interface{ DynMethodMissing(...any) any })
	if !ok {
		return nil
	}
	if m, ok := v.(interface{ DynRespondToMissingQ(...any) any }); ok && !rbTruthy(m.DynRespondToMissingQ(Symbol(name), Boolean(true))) {
		return nil
	}
	defer func() {
		if e := recover(); e != nil {
			if _, none := e.(NoMethodErrorI); !none {
				panic(e)
			}
			got = nil
		}
	}()
	return r.DynMethodMissing(Symbol(name))
}

// rbJoining is an Array being joined and the ones it is inside.
type rbJoining struct {
	a  any
	up *rbJoining
}

// rbJoinPart is element x's text in a join of the Array in: MRI's order, a String, to_str, an Array or to_ary joined with
// the same separator, then to_s.
func rbJoinPart(x any, sep string, in any, up *rbJoining) string {
	switch rbUnbox(x).(type) {
	case nil, String, Symbol, Integer, Float, Boolean:
		return string(rbToS(x))
	}
	v := rbUnbox(x)
	a, ok := v.(Array_Any)
	if !ok {
		if s, ok := rbCheckStr(v); ok {
			return string(s)
		}
		got, ok := rbCheckAry(v)
		if !ok {
			return string(rbToS(x))
		}
		a = got
	}
	inner := a._ToAny()
	here := &rbJoining{in, up}
	for j := here; j != nil; j = j.up {
		if j.a == any(inner) {
			panic(NewArgumentError(Ref(String("recursive array join"))))
		}
	}
	parts := make([]string, len(inner.s))
	for i, y := range inner.s {
		parts[i] = rbJoinPart(y, sep, inner, here)
	}
	return strings.Join(parts, sep)
}
