//go:build rugaroo_prelude

package prelude

// rbImmName is how MRI names an operator's bad argument: immediates by inspect, anything else by class.
func rbImmName(b any) string {
	switch b.(type) {
	case nil, Boolean, Integer, Float, Symbol:
		return string(rbInspect(b))
	}
	return rbClassName(b)
}

// rbCoerceErr is MRI's coerce failure at a numeric operator, for --union-check=runtime's argument arm (decision 542).
func rbCoerceErr(b any, into string) *TypeError {
	return NewTypeError(Ref(String(rbImmName(b) + " can't be coerced into " + into)))
}

// rbCmpErrOf is rbCmpErr by the receiver's class name, which an untyped Go constant receiver would lose (decision 542).
func rbCmpErrOf(recv string, b any) *ArgumentError {
	return NewArgumentError(Ref(String("comparison of " + recv + " with " + rbImmName(b) + " failed")))
}
