//go:build rugaroo_prelude

// Package prelude is concatenated verbatim into the output (loadPreludeGo). `go vet -tags rugaroo_prelude ./prelude/go` type-checks it against generated stubs for the types generated code declares (0_stubs.go, decision 154).
package prelude

import (
	"runtime"
	"strconv"
	"strings"
	"syscall"
)

// rbWithCause gives e the exception being handled (r_ in a rescue clause) as its cause, as MRI's raise does, unless e already has one or is that exception itself.
func rbWithCause(e, handled any) any {
	h, ok := handled.(ExceptionI)
	if !ok || e == handled {
		return e
	}
	if x, ok := e.(interface{ __SetCause(ExceptionI) }); ok {
		x.__SetCause(h)
	}
	return e
}

// rbErrnoOf is SystemCallError#errno: the platform's number for an Errno class rugaroo raises.
func rbErrnoOf(e any) *Integer {
	if x, ok := e.(interface{ rbErrnoClass() any }); ok { // a program's subclass of one
		e = x.rbErrnoClass()
	}
	var n syscall.Errno
	switch e.(type) {
	case *Errno_ENOENT:
		n = syscall.ENOENT
	case *Errno_EBADF:
		n = syscall.EBADF
	case *Errno_EEXIST:
		n = syscall.EEXIST
	case *Errno_EACCES:
		n = syscall.EACCES
	case *Errno_EISDIR:
		n = syscall.EISDIR
	case *Errno_ENOTDIR:
		n = syscall.ENOTDIR
	case *Errno_ENOTEMPTY:
		n = syscall.ENOTEMPTY
	case *Errno_EBUSY:
		n = syscall.EBUSY
	case *Errno_ESPIPE:
		n = syscall.ESPIPE
	case *Errno_EROFS:
		n = syscall.EROFS
	case *Errno_ELOOP:
		n = syscall.ELOOP
	case *Errno_EINVAL:
		n = syscall.EINVAL
	case *Errno_ECHILD:
		n = syscall.ECHILD
	case *Errno_ESRCH:
		n = syscall.ESRCH
	case *Errno_EPERM:
		n = syscall.EPERM
	case interface{ _Errno_EAGAIN() *Errno_EAGAIN }: // IO::EAGAINWaitReadable too
		n = syscall.EAGAIN
	case *Errno_ECONNREFUSED:
		n = syscall.ECONNREFUSED
	case *Errno_EADDRINUSE:
		n = syscall.EADDRINUSE
	case *Errno_EADDRNOTAVAIL:
		n = syscall.EADDRNOTAVAIL
	case *Errno_EPIPE:
		n = syscall.EPIPE
	case *Errno_ECONNRESET:
		n = syscall.ECONNRESET
	case *Errno_ECONNABORTED:
		n = syscall.ECONNABORTED
	case *Errno_EALREADY:
		n = syscall.EALREADY
	case *Errno_ENOTCONN:
		n = syscall.ENOTCONN
	case *Errno_EISCONN:
		n = syscall.EISCONN
	case *Errno_EDESTADDRREQ:
		n = syscall.EDESTADDRREQ
	case *Errno_ETIMEDOUT:
		n = syscall.ETIMEDOUT
	case *Errno_EHOSTUNREACH:
		n = syscall.EHOSTUNREACH
	case *Errno_ENETUNREACH:
		n = syscall.ENETUNREACH
	case *Errno_EAFNOSUPPORT:
		n = syscall.EAFNOSUPPORT
	case *Errno_EMFILE:
		n = syscall.EMFILE
	case *Errno_ENOTTY:
		n = syscall.ENOTTY
	case *Errno_ENODEV:
		n = syscall.ENODEV
	case *Errno_ENOSYS:
		n = syscall.ENOSYS
	case *Errno_EOPNOTSUPP:
		n = syscall.EOPNOTSUPP
	case *Errno_ERANGE:
		n = syscall.ERANGE
	default:
		return nil
	}
	v := Integer(n)
	return &v
}

// rbRaiseValue is what a gem's `raise x` or `raise klass, msg` raises when x or klass is held untyped (decision 233):
// an exception as it is, a String as a RuntimeError, a class through its new (with msg when given).
func rbRaiseValue(x any, msg any) ExceptionI {
	switch v := rbUnbox(x).(type) {
	case ExceptionI:
		return v
	case String:
		return NewRuntimeError(Ref(v))
	}
	var args []any
	if msg != nil {
		args = append(args, msg)
	}
	if e, ok := rbDynNew(rbCall, x, args...).(ExceptionI); ok {
		return e
	}
	return NewTypeError(Ref(String("exception class/object expected")))
}

// rbStrerror is C's strerror text for errno n, capitalized as MRI's messages print it.
func rbStrerror(n int) string {
	s := syscall.Errno(n).Error()
	if s == "" || strings.HasPrefix(s, "errno ") {
		if runtime.GOOS == "linux" {
			return "Unknown error " + strconv.Itoa(n)
		}
		return "Unknown error: " + strconv.Itoa(n)
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// rbSysMessage is the message of `Errno::X.new(m)` (genNew): MRI's, the error's text then the given one
// (`Invalid argument - x`, `Invalid argument @ location - x`); one rugaroo's runtime built already starts with the text.
func rbSysMessage(e any, m *String) *String {
	n := rbErrnoOf(e)
	if n == nil {
		return m
	}
	s := rbStrerror(int(*n))
	switch {
	case m == nil:
		return Ref(String(s))
	case strings.HasPrefix(string(*m), "@ "):
		return Ref(String(s + " " + string(*m)))
	case strings.HasPrefix(string(*m), s):
		return m
	}
	return Ref(String(s + " - " + string(*m)))
}

// rbSysLocMessage is `Errno::X.new(m, location)`'s message before rbSysMessage puts the error's text first.
func rbSysLocMessage(loc String, m *String) *String {
	return Ref(String("@ " + string(loc) + " - " + string(rbDerefOrNil(m))))
}

// rbSysUnknown is `SystemCallError.new(m)`'s message.
func rbSysUnknown(m *String) *String {
	if m == nil {
		return Ref(String("unknown error"))
	}
	return Ref("unknown error - " + *m)
}

// rbSysErrorNew is `SystemCallError.new(errno)`, `(msg, errno)` and `(msg, errno, location)`: the errno's own class when
// it has one, else a SystemCallError that keeps the number.
func rbSysErrorNew(args ...any) SystemCallErrorI {
	msg, num := any(nil), rbUnbox(args[0])
	if len(args) > 1 {
		msg, num = num, rbUnbox(args[1])
	} else if s, ok := rbImplicitConv[String](num); ok {
		msg, num = s, nil
	}
	var m *String
	if msg != nil {
		m = Ref(rbAs[String](msg, "String"))
	}
	if num == nil {
		return NewSystemCallError(rbSysUnknown(m))
	}
	n := rbIndexEnd(num)
	s := rbStrerror(int(n))
	if len(args) > 2 {
		if loc := rbUnbox(args[2]); loc != nil {
			s += " @ " + string(rbAs[String](loc, "String"))
		}
	}
	if m != nil {
		s += " - " + string(*m)
	}
	if e := rbErrnoNew(syscall.Errno(n), Ref(String(s))); e != nil {
		return e
	}
	e := NewSystemCallError(Ref(String(s)))
	e.__errno = rbSome(n)
	return e
}

// rbErrnoNew is an instance of n's Errno class; nil without one, or when it is one the program did not load
// (errno_process.rb).
func rbErrnoNew(n syscall.Errno, m *String) SystemCallErrorI {
	switch n {
	case syscall.ENOENT:
		return NewErrno_ENOENT(m)
	case syscall.EBADF:
		return NewErrno_EBADF(m)
	case syscall.EEXIST:
		return NewErrno_EEXIST(m)
	case syscall.EACCES:
		return NewErrno_EACCES(m)
	case syscall.EISDIR:
		return NewErrno_EISDIR(m)
	case syscall.ENOTDIR:
		return NewErrno_ENOTDIR(m)
	case syscall.ENOTEMPTY:
		return NewErrno_ENOTEMPTY(m)
	case syscall.EBUSY:
		return NewErrno_EBUSY(m)
	case syscall.ESPIPE:
		return NewErrno_ESPIPE(m)
	case syscall.EROFS:
		return NewErrno_EROFS(m)
	case syscall.ELOOP:
		return NewErrno_ELOOP(m)
	case syscall.EINVAL:
		return NewErrno_EINVAL(m)
	case syscall.ECHILD:
		return NewErrno_ECHILD(m)
	case syscall.ECONNREFUSED:
		return NewErrno_ECONNREFUSED(m)
	case syscall.EADDRINUSE:
		return NewErrno_EADDRINUSE(m)
	case syscall.EADDRNOTAVAIL:
		return NewErrno_EADDRNOTAVAIL(m)
	case syscall.EPIPE:
		return NewErrno_EPIPE(m)
	case syscall.ECONNRESET:
		return NewErrno_ECONNRESET(m)
	case syscall.ECONNABORTED:
		return NewErrno_ECONNABORTED(m)
	case syscall.EALREADY:
		return NewErrno_EALREADY(m)
	case syscall.ENOTCONN:
		return NewErrno_ENOTCONN(m)
	case syscall.EISCONN:
		return NewErrno_EISCONN(m)
	case syscall.EDESTADDRREQ:
		return NewErrno_EDESTADDRREQ(m)
	case syscall.ETIMEDOUT:
		return NewErrno_ETIMEDOUT(m)
	case syscall.EHOSTUNREACH:
		return NewErrno_EHOSTUNREACH(m)
	case syscall.ENETUNREACH:
		return NewErrno_ENETUNREACH(m)
	case syscall.EAFNOSUPPORT:
		return NewErrno_EAFNOSUPPORT(m)
	case syscall.EMFILE:
		return NewErrno_EMFILE(m)
	case syscall.ENOTTY:
		return NewErrno_ENOTTY(m)
	case syscall.ENODEV:
		return NewErrno_ENODEV(m)
	case syscall.ENOSYS:
		return NewErrno_ENOSYS(m)
	case syscall.EOPNOTSUPP:
		return NewErrno_EOPNOTSUPP(m)
	case syscall.ERANGE:
		return NewErrno_ERANGE(m)
	case syscall.EAGAIN:
		return NewErrno_EAGAIN(m)
	case syscall.ESRCH, syscall.EPERM:
		if rbKillErrnoHook != nil {
			e, _ := rbKillErrnoHook(n, strings.TrimPrefix(string(*m), rbStrerror(int(n)))).(SystemCallErrorI)
			return e
		}
	}
	return nil
}
