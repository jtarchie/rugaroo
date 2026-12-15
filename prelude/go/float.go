//go:build rugaroo_prelude

// Package prelude is concatenated verbatim into the output (loadPreludeGo). `go vet -tags rugaroo_prelude ./prelude/go` type-checks it against generated stubs for the types generated code declares (0_stubs.go, decision 154).
package prelude

import (
	"errors"
	"math"
	"math/big"
	"strconv"
	"strings"
)

// rbStrictFloat is Kernel#Float(str): String#to_f's syntax (rbFloatPrefix),
// or a hex float, covering the whole string bar surrounding whitespace.
// Out-of-range values become ±Infinity or 0 as in MRI, minus its warning.
func rbStrictFloat(s String) Float {
	t := strings.Trim(string(s), " \t\n\v\f\r")
	body := strings.TrimLeft(t, "+-")
	var f float64
	var err error
	switch {
	case len(t)-len(body) > 1:
		err = strconv.ErrSyntax
	case len(body) > 2 && strings.EqualFold(body[:2], "0x") && body[2] == '_': // Go lets an underscore follow the prefix; MRI does not
		err = strconv.ErrSyntax
	case len(body) > 2 && strings.EqualFold(body[:2], "0x"):
		if f, err = strconv.ParseFloat(t, 64); err != nil && !strings.ContainsAny(body, "pP") {
			f, err = strconv.ParseFloat(t+"p0", 64)
		}
	default:
		if m := rbFloatPrefix.FindStringSubmatchIndex(t); m != nil && m[3] == len(t) {
			f, err = strconv.ParseFloat(strings.ReplaceAll(t, "_", ""), 64)
		} else {
			err = strconv.ErrSyntax
		}
	}
	if err != nil && !errors.Is(err, strconv.ErrRange) {
		panic(NewArgumentError(Ref("invalid value for Float(): " + rbStringInspect(string(s)))))
	}
	return Float(f)
}

// rbFloatStep is MRI's ruby_float_step: n steps counted up front with its
// rounding allowance, each value beg + i*unit, the last clamped to end.
func rbFloatStep(beg, end, unit float64, yield func(Float) bool) {
	rbFloatStepX(beg, end, unit, false, yield)
}

// rbFloatStepX is rbFloatStep with MRI's exclusive-end count (ruby_float_step_size), so (1.0...55.6).step(18.2) ends at 55.599999999999994.
func rbFloatStepX(beg, end, unit float64, excl bool, yield func(Float) bool) {
	if unit == 0 {
		panic(NewArgumentError(Ref(String("step can't be 0"))))
	}
	if math.IsInf(unit, 0) {
		if unit > 0 && (beg < end || !excl && beg == end) || unit < 0 && (beg > end || !excl && beg == end) {
			yield(Float(beg))
		}
		return
	}
	n := (end - beg) / unit
	errAllow := (math.Abs(beg) + math.Abs(end) + math.Abs(end-beg)) / math.Abs(unit) * 2.220446049250313e-16
	if errAllow > 0.5 {
		errAllow = 0.5
	}
	if excl {
		if n <= 0 {
			return
		}
		if n < 1 {
			n = 0
		} else {
			n = math.Floor(n - errAllow)
		}
		if d := (n+1)*unit + beg; beg < end && d < end || beg > end && d > end {
			n++
		}
	} else {
		if n < 0 {
			return
		}
		n = math.Floor(n + errAllow)
	}
	for i := 0.0; i <= n; i++ {
		d := i*unit + beg
		if unit >= 0 && end < d || unit < 0 && end > d {
			d = end
		}
		if !yield(Float(d)) {
			return
		}
	}
}

// rbFloatDigits is MRI's Float#round (mode 3 half up, 4 half even, 5 half down), #floor (0) and #ceil (1) for digits nd > 0: a number already exact at nd
// digits is itself (float_round_overflow), one too small rounds to 0.0 (float_round_underflow), more than 14 digits go through
// an exact Rational because pow(10, nd) is no longer exact, and the rest scale by pow(10, nd) with a one-step correction.
func rbFloatDigits(x float64, nd int, mode int) float64 {
	if x == 0 || mode >= 3 && (math.IsInf(x, 0) || math.IsNaN(x)) {
		return x
	}
	_, binexp := math.Frexp(x)
	var over, under int
	if binexp > 0 {
		over, under = binexp/4, binexp/3+1
	} else {
		over, under = binexp/3-1, binexp/4
	}
	if nd >= 17-over {
		return x
	}
	if nd < -under && (mode >= 3 || mode == 0 && x > 0 || mode == 1 && x < 0) {
		return 0
	}
	if nd > 14 {
		if math.IsInf(x, 0) || math.IsNaN(x) {
			panic(NewFloatDomainError(Ref(rbFloatToS(x))))
		}
		scale := new(big.Rat).SetInt(new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(nd)), nil))
		v := new(big.Rat).SetFloat64(x)
		v.Mul(v, scale)
		q := new(big.Int)
		switch mode {
		case 0:
			q.Div(v.Num(), v.Denom()) // Euclidean: floor, as the denominator is positive
		case 1:
			q.Neg(q.Div(new(big.Int).Neg(v.Num()), v.Denom()))
		default: // MRI's nurat_round_half_up/even/down: (2|n| + d) / 2d, an exact tie to even, or one less before dividing
			twice := new(big.Int).Lsh(new(big.Int).Abs(v.Num()), 1)
			twice.Add(twice, v.Denom())
			if mode == 5 {
				twice.Sub(twice, big.NewInt(1))
			}
			rem := new(big.Int)
			q.QuoRem(twice, new(big.Int).Lsh(v.Denom(), 1), rem)
			if mode == 4 && rem.Sign() == 0 {
				q.SetBit(q, 0, 0)
			}
			if v.Sign() < 0 {
				q.Neg(q)
			}
		}
		return rbBigFdiv(q, scale.Num()) // MRI's Rational#to_f (rb_int_fdiv_double), not a correctly rounded quotient
	}
	f := math.Pow(10, float64(nd))
	switch mode {
	case 0:
		mul := math.Floor(x * f)
		if res := (mul + 1) / f; res <= x {
			return res
		}
		return mul / f
	case 1: // no step back, unlike floor: 0.000253.ceil(6) is 0.000254 as x*f is 253.00000000000003
		return math.Ceil(x*f) / f
	}
	return rbRoundHalf(x, f, mode) / f
}

// rbRoundHalf is MRI's round_half_up (mode 3), round_half_even (4) and round_half_down (5): x*s rounded to an integral
// Float, a tie (in x, checked by dividing back) going up, to even, or down. The float64 conversions stop Go fusing a
// multiply into the following add (an FMA rounds once where MRI rounds twice).
func rbRoundHalf(x, s float64, mode int) float64 {
	switch mode {
	case 4:
		u, v := math.Modf(x)
		us, vs := float64(u*s), float64(v*s)
		var f, d float64
		switch {
		case x > 0:
			f = math.Floor(vs)
			uf := us + f
			switch d = vs - f; {
			case d > 0.5:
				d = 1
			case d == 0.5 || (uf+0.5)/s <= x:
				d = math.Mod(uf, 2)
			default:
				d = 0
			}
			x = f + d
		case x < 0:
			f = math.Ceil(vs)
			uf := us + f
			switch d = f - vs; {
			case d > 0.5:
				d = 1
			case d == 0.5 || (uf-0.5)/s >= x:
				d = math.Mod(-uf, 2)
			default:
				d = 0
			}
			x = f - d
		}
		return us + x
	case 5:
		f := math.Round(float64(x * s))
		if x > 0 {
			if (f-0.5)/s >= x {
				f--
			}
		} else if (f+0.5)/s <= x {
			f++
		}
		return f
	}
	f := math.Round(float64(x * s))
	if s == 1 {
		return f
	}
	if x > 0 {
		if (f+0.5)/s <= x {
			f++
		}
	} else if (f-0.5)/s >= x {
		f--
	}
	return f
}

// rbFloDivmod is MRI's flodivmod: fmod, then the quotient (x-mod)/y rounded when both parts are wanted (divmod; % skips
// it), both stepped once when mod's sign differs from y's. 1.0.divmod(0.1) is [9, 0.0999...], where floor(x/y) is 10.
func rbFloDivmod(x, y float64, both bool) (float64, float64) {
	if math.IsNaN(y) {
		return y, y
	}
	if y == 0 {
		panic(NewZeroDivisionError(Ref(String("divided by 0"))))
	}
	mod := x
	if x != 0 && (!math.IsInf(y, 0) || math.IsInf(x, 0)) {
		mod = math.Mod(x, y)
	}
	if !both { // % alone: no quotient to compute
		if y*mod < 0 {
			mod += y
		}
		return 0, mod
	}
	div := x
	if !math.IsInf(x, 0) || math.IsInf(y, 0) {
		div = math.Round((x - mod) / y)
	}
	if y*mod < 0 {
		mod += y
		div--
	}
	return div, mod
}

// rbIntFdiv is MRI's rb_int_fdiv_double for two Integers that fit 64 bits: divided by their gcd, then a fixnum over a
// fixnum below 2**53 is a double division of the two converted (not correctly rounded: MRI's answer), anything wider
// goes to rbBigFdiv. Fixnums are MRI's, below 2**62.
func rbIntFdiv(x, y Integer) float64 {
	const fix = 1 << 62
	if y == 0 {
		return rbDoubleDiv(float64(x), 0)
	}
	if x > -fix && x < fix && y > -fix && y < fix {
		a, b := x, y
		for b != 0 {
			a, b = b, a%b
		}
		if a < 0 {
			a = -a
		}
		if a > 1 {
			x, y = x/a, y/a
		}
		if y > -(1<<53) && y < 1<<53 {
			return float64(x) / float64(y)
		}
	}
	return rbBigFdiv(big.NewInt(int64(x)), big.NewInt(int64(y)))
}

// rbDoubleDiv is MRI's double_div_double: x/0.0 is NaN for x == 0, else an infinity of the divisor's sign.
func rbDoubleDiv(x, y float64) float64 {
	if y != 0 {
		return x / y
	}
	if x == 0 {
		return math.NaN()
	}
	if math.Signbit(y) {
		return x * math.Inf(-1)
	}
	return x * math.Inf(1)
}

// rbBigFdiv is rb_int_fdiv_double for any two Integers: gcd-reduced, then fix_fdiv_double or rb_big_fdiv_double by
// which of the two are fixnums (below 2**62), with big_fdiv_int's truncated quotient of a 128-bit-or-wider dividend
// by a 64-bit divisor where MRI takes it. ponytail: big2dbl's rounding is taken as Go's nearest-even.
func rbBigFdiv(x, y *big.Int) float64 {
	if y.Sign() == 0 { // a Bignum past Float's range goes to big_fdiv_int and divides by 0
		f, _ := new(big.Float).SetInt(x).Float64()
		if math.IsInf(f, 0) {
			panic(NewZeroDivisionError(Ref(String("divided by 0"))))
		}
		return rbDoubleDiv(f, 0)
	}
	if g := new(big.Int).GCD(nil, nil, new(big.Int).Abs(x), new(big.Int).Abs(y)); g.Cmp(big.NewInt(1)) > 0 {
		x, y = new(big.Int).Quo(x, g), new(big.Int).Quo(y, g)
	}
	fixnum := func(v *big.Int) bool { return v.IsInt64() && v.Int64() > -(1<<62) && v.Int64() < 1<<62 }
	xf, yf := fixnum(x), fixnum(y)
	switch {
	case xf && yf && y.Int64() > -(1<<53) && y.Int64() < 1<<53:
		return rbDoubleDiv(float64(x.Int64()), float64(y.Int64()))
	case !xf && yf:
		dx, _ := new(big.Float).SetInt(x).Float64()
		if !math.IsInf(dx, 0) {
			return rbDoubleDiv(dx, float64(y.Int64()))
		}
	}
	// big_fdiv_int: y to 64 bits
	ey := y.BitLen() - 64
	return rbBigFdivBy(x, rbBigShift(y, ey), ey)
}

// rbBigFdivFloat is rb_big_fdiv_double for an Integer over a Float: a double division, unless x is past Float's
// range, where big_fdiv_float divides by y's 53-bit mantissa ((10**400).fdiv(1e300) is 1e100).
func rbBigFdivFloat(x *big.Int, y float64) float64 {
	dx, _ := new(big.Float).SetInt(x).Float64()
	if math.IsNaN(y) || !math.IsInf(dx, 0) {
		return rbDoubleDiv(dx, y)
	}
	frac, e := math.Frexp(y)
	m, _ := big.NewFloat(math.Ldexp(frac, 53)).Int(nil)
	return rbBigFdivBy(x, m, e-53)
}

// rbBigFdivBy is MRI's big_fdiv: x shifted to 128..160 bits, divided (truncating) by ys, a divisor already shifted
// right by ey bits, and the quotient scaled back.
func rbBigFdivBy(x, ys *big.Int, ey int) float64 {
	ex := x.BitLen() - 128
	if ex > 32 {
		ex -= 32
	} else if ex > 0 {
		ex = 0
	}
	z := new(big.Int).Quo(rbBigShift(x, ex), ys)
	f, _ := new(big.Float).SetInt(z).Float64()
	return math.Ldexp(f, ex-ey)
}

// rbBigShift is MRI's big_shift: right by n (flooring, as two's complement), left for n < 0.
func rbBigShift(x *big.Int, n int) *big.Int {
	if n < 0 {
		return new(big.Int).Lsh(x, uint(-n))
	}
	return new(big.Int).Rsh(x, uint(n))
}
