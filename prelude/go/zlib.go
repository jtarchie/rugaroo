//go:build rugaroo_prelude

// Package prelude is concatenated verbatim into the output (loadPreludeGo). `go vet -tags rugaroo_prelude ./prelude/go` type-checks it against generated stubs for the types generated code declares (0_stubs.go, decision 154).
package prelude

import (
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"errors"
	"io"
)

// rbZlibErr is the exception MRI raises for a failed inflate: zlib's own
// messages ("incorrect header check", "incorrect data check"), and a
// BufError for input that ends early.
func rbZlibErr(err error) any {
	switch {
	case errors.Is(err, zlib.ErrHeader):
		return NewZlib_DataError(Ref(String("incorrect header check")))
	case errors.Is(err, zlib.ErrChecksum):
		return NewZlib_DataError(Ref(String("incorrect data check")))
	case errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, io.EOF):
		return NewZlib_BufError(Ref(String("buffer error")))
	}
	return NewZlib_DataError(Ref(String(err.Error())))
}

// rbGzipErr is Zlib::GzipFile::Error as MRI words it for a bad gzip stream.
func rbGzipErr(err error) any {
	switch {
	case errors.Is(err, gzip.ErrHeader):
		return NewZlib_GzipFile_Error(Ref(String("not in gzip format")))
	case errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, io.EOF):
		return NewZlib_GzipFile_Error(Ref(String("unexpected end of string")))
	}
	return NewZlib_GzipFile_Error(Ref(String(err.Error())))
}

// rbUnread puts b back in front of the reader's position, ahead of what is left (GzipReader#ungetc/ungetbyte).
func (self *Zlib_GzipReader) rbUnread(b []byte) {
	s := self.sio
	s.mu.Lock()
	defer s.mu.Unlock()
	rest := append(append([]byte{}, b...), s.buf[min(s.pos, len(s.buf)):]...)
	s.buf = append(s.buf[:min(s.pos, len(s.buf)):min(s.pos, len(s.buf))], rest...)
}

// rbFeed adds a chunk to an Inflate's input (nil ends it) and moves what is newly decoded to pending: the whole input
// is decoded again each time, so a chunk may end anywhere. After the stream's end input passes through as it is.
func (self *Zlib_Inflate) rbFeed(str *String) {
	if self.done {
		if str != nil {
			self.pending = append(self.pending, *str...)
		}
		return
	}
	if str != nil {
		self.in = append(self.in, *str...)
	}
	if len(self.in) < 2 {
		return
	}
	zr, err := zlib.NewReader(bytes.NewReader(self.in))
	var out []byte
	if err == nil {
		out, err = io.ReadAll(zr)
	}
	if len(out) > self.given {
		self.pending = append(self.pending, out[self.given:]...)
		self.given = len(out)
	}
	switch {
	case err == nil:
		self.done = true
	case str == nil && errors.Is(err, io.ErrUnexpectedEOF):
		panic(NewZlib_BufError(Ref(String("buffer error"))))
	case !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF):
		panic(rbZlibErr(err))
	}
	if str == nil {
		self.done = true
	}
}
