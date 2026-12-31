//go:build rugaroo_prelude

package prelude

// rbAnyViewer is a Range or Enumerator whose element type only generic code names: an untyped call answers through its
// `[any]` view, so the wrappers are not compiled again for each such type (decision 302).
type rbAnyViewer interface{ _AnyView() any }

func rbRangeView[E comparable](r *Range[E]) any { return r._ToAny() }

// rbSeqViewer is either one as an Enumerator over its elements, for a blockless call whose own Enumerator is of a bigger
// type (each_slice's, of Arrays).
type rbSeqViewer interface{ _SeqView() *Enumerator[any] }

func (self *Range[E]) _SeqView() *Enumerator[any] { return rbRangeSeq(self) }

func (self *Enumerator[E]) _SeqView() *Enumerator[any] { return rbEnumeratorSeq(self) }

// rbSeqNamed is v's view for a call that names its receiver: the Enumerator `r.select` answers is of r, not of r.each.
func rbSeqNamed(v rbSeqViewer) *Enumerator[any] {
	e := v._SeqView()
	e.meth = ""
	return e
}

// rbRangeSeqViewer is a Range alone.
type rbRangeSeqViewer interface {
	Range_Any
	rbSeqViewer
}

func rbEnumeratorView[E comparable](e *Enumerator[E]) any { return rbEnumeratorSeq(e) }

func rbRangeSeq[E comparable](r *Range[E]) *Enumerator[any] {
	return &Enumerator[any]{seq: rbElemSeq(func(yield func(E) bool) { rbRangeEach(r, yield) }), recv: r, meth: "each"}
}

func rbEnumeratorSeq[E comparable](e *Enumerator[E]) *Enumerator[any] {
	return &Enumerator[any]{seq: rbElemSeq(e.seq), recv: e.recv, meth: e.meth, size: e.size, res: e.res}
}

// rbElemSeq reads seq's elements as they come, each as its Ruby value; a pair is the Array it stands for, which orders and
// splats as one.
func rbElemSeq[E comparable](seq func(func(E) bool)) func(func(any) bool) {
	var zero E
	_, tuple := any(zero).(interface{ _ToAny() *Array[any] })
	if _, array := any(zero).(rbView); array {
		tuple = false
	}
	return func(yield func(any) bool) {
		seq(func(x E) bool {
			if tuple {
				t, _ := rbTupleArray(x)
				return yield(t)
			}
			return yield(rbElem(x))
		})
	}
}

// rbAnyTwin is twin's answer on r's view, with recv in place of that view.
func rbAnyTwin(r rbSeqViewer, twin func(*Enumerator[any], []any) any, args []any, recv any) any {
	view := r._SeqView()
	return rbAnyViewOut(twin(view, args), view, recv)
}

// rbAnyTwinArm is rbAnyTwin for a dispatcher, which has no answer for a call with a block.
func rbAnyTwinArm(r rbSeqViewer, twin func(*Enumerator[any], []any) any, args []any, recv any) (any, bool) {
	blk, args := rbPopBlock(args)
	if blk != nil {
		return nil, false
	}
	return rbAnyTwin(r, twin, args, recv), true
}

// rbAnyViewOut is what a call on view answered, with recv where that names the view: the receiver itself when the
// method answers self (`each`, `each_slice`), or the source of a new Enumerator.
func rbAnyViewOut(out, view, recv any) any {
	if out == view {
		return recv
	}
	if e, ok := out.(interface{ rbNameRecv(view, recv any) }); ok {
		e.rbNameRecv(view, recv)
	}
	return out
}

// rbNameRecv has e name recv as its source where it names view.
func (self *Enumerator[E]) rbNameRecv(view, recv any) {
	if self.recv == view {
		self.recv = recv
	}
}

// rbBlockCond is a block's value as the condition a core method reads it for: any value will do.
func rbBlockCond(v any) Boolean {
	if b, ok := v.(Boolean); ok {
		return b
	}
	return Boolean(rbTruthy(rbUnbox(v)))
}
