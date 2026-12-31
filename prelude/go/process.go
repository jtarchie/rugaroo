//go:build rugaroo_prelude

// Package prelude is concatenated verbatim into the output (loadPreludeGo). `go vet -tags rugaroo_prelude ./prelude/go` type-checks it against generated stubs for the types generated code declares (0_stubs.go, decision 154).
package prelude

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// rbProcessStart anchors the monotonic clock; Go's time.Since reads the monotonic reading it carries.
var rbProcessStart = time.Now()

// rbClockGettimeUnit is clock_gettime(id, unit): MRI's units, a Float for :float_* and an Integer otherwise.
func rbClockGettimeUnit(id int, unit string) any {
	s := float64(rbClockGettime(id))
	switch unit {
	case "float_second":
		return Float(s)
	case "float_millisecond":
		return Float(s * 1e3)
	case "float_microsecond":
		return Float(s * 1e6)
	case "second":
		return Integer(s)
	case "millisecond":
		return Integer(s * 1e3)
	case "microsecond":
		return Integer(s * 1e6)
	case "nanosecond":
		return Integer(s * 1e9)
	}
	panic(NewArgumentError(Ref(String("unexpected unit: " + unit))))
}

// The platform's clock ids (time.h).
var rbClockMonotonic, rbClockCPUTime = rbClockIDs()

func rbClockIDs() (monotonic, cpu int) {
	if runtime.GOOS == "darwin" {
		return 6, 12
	}
	return 1, 2
}

func rbClockGettime(id int) Float {
	switch id {
	case 0:
		return Float(float64(time.Now().UnixNano()) / 1e9)
	case rbClockMonotonic:
		return Float(time.Since(rbProcessStart).Seconds())
	case rbClockCPUTime:
		var ru syscall.Rusage
		if err := syscall.Getrusage(syscall.RUSAGE_SELF, &ru); err != nil {
			panic(NewStandardError(Ref(String(err.Error()))))
		}
		return Float(time.Duration(ru.Utime.Nano() + ru.Stime.Nano()).Seconds())
	}
	panic(NewErrno_EINVAL(Ref(String(fmt.Sprintf("Invalid argument - clock_gettime(%d)", id)))))
}

// rbLastStatus is `$?`: the status of the last system or backtick command.
// ponytail: one for the program, where MRI's is per thread.
var rbLastStatus atomic.Pointer[Process_Status]

// rbShellMeta are the characters that make MRI hand a command string to /bin/sh rather than exec its words directly.
const rbShellMeta = "*?{}[]<>()~&|\\$;'`\"\n#="

// rbShellWords are the reserved words and special built-ins MRI also sends to sh.
var rbShellWords = map[string]bool{
	"!": true, ".": true, ":": true, "break": true, "case": true, "continue": true, "do": true, "done": true,
	"elif": true, "else": true, "esac": true, "eval": true, "exec": true, "exit": true, "export": true,
	"fi": true, "for": true, "if": true, "in": true, "readonly": true, "return": true, "set": true,
	"shift": true, "then": true, "times": true, "trap": true, "unset": true, "until": true, "while": true,
}

// rbNoNul is MRI's StringValueCStr check.
func rbNoNul(s string) {
	if strings.IndexByte(s, 0) >= 0 {
		panic(NewArgumentError(Ref(String("string contains null byte"))))
	}
}

// rbCommand: several arguments exec directly, one string goes through sh -c when it has shell syntax (MRI's rule).
func rbCommand(cmd string, args []String) *exec.Cmd {
	for _, s := range append([]String{String(cmd)}, args...) {
		rbNoNul(string(s))
	}
	if len(args) > 0 {
		rest := make([]string, len(args))
		for i, a := range args {
			rest[i] = string(a)
		}
		return exec.Command(cmd, rest...) //nolint:gosec // running the program's command is the point
	}
	words := strings.Fields(cmd)
	if len(words) == 0 {
		words = []string{""}
	}
	if strings.ContainsAny(cmd, rbShellMeta) || rbShellWords[words[0]] {
		return exec.Command("/bin/sh", "-c", cmd) //nolint:gosec // as MRI, a string with shell syntax goes to sh
	}
	return exec.Command(words[0], words[1:]...) //nolint:gosec // running the program's command is the point
}

// rbRunCommand flushes stdout first, as MRI does before a spawn; started is false when the program could not run.
func rbRunCommand(c *exec.Cmd) (started bool) {
	rbFlush()
	err := c.Run()
	var ee *exec.ExitError
	if err != nil && !errors.As(err, &ee) {
		rbLastStatus.Store(&Process_Status{code: 127})
		return false
	}
	rbLastStatus.Store(rbStatusOf(c))
	return true
}

// rbStatusOf reads a waited command's exit code, or the signal that ended it (ExitCode is -1 then), into a Process::Status.
func rbStatusOf(c *exec.Cmd) *Process_Status {
	st := &Process_Status{}
	if c.Process != nil {
		st.pid = c.Process.Pid
	}
	if ps := c.ProcessState; ps != nil {
		if ws, ok := ps.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			st.sig, st.core = int(ws.Signal()), ws.CoreDump()
		} else {
			st.code = ps.ExitCode()
		}
	}
	return st
}

// rbStatusString is Process::Status#to_s: "pid 7 exit 3", or "pid 7 SIGKILL (signal 9)".
func rbStatusString(st *Process_Status) String {
	if st.sig != 0 {
		return String(fmt.Sprintf("pid %d SIG%s (signal %d)", st.pid, rbSignalName(syscall.Signal(st.sig)), st.sig))
	}
	return String(fmt.Sprintf("pid %d exit %d", st.pid, st.code))
}

// rbSystemFull is system with spawn's arguments: env Hash, command forms and redirections (decision 591).
func rbSystemFull(args []any) *Boolean {
	c, closers := rbSpawnCmd(args, nil)
	started := rbRunCommand(c)
	for _, f := range closers {
		_ = f.Close()
	}
	if !started {
		return nil
	}
	st := rbLastStatus.Load()
	return Ref(Boolean(st.sig == 0 && st.code == 0))
}

func rbBacktick(cmd string) String {
	c := rbCommand(cmd, nil)
	var out strings.Builder
	c.Stdin, c.Stdout, c.Stderr = os.Stdin, &out, os.Stderr
	if !rbRunCommand(c) {
		panic(NewErrno_ENOENT(Ref(String("No such file or directory - " + cmd))))
	}
	return String(out.String())
}

// rbChildren: spawned, unwaited children by pid; a goroutine waiting on each closes done (decision 107).
var (
	rbChildrenMu sync.Mutex
	rbChildren   = map[int]*rbChild{}
)

type rbChild struct {
	cmd  *exec.Cmd
	done chan struct{}
	// the exit info is in cmd.ProcessState once done is closed
}

// rbStartChild flushes stdout, starts c, closes the parent's copies of its redirection files and registers it for Process.wait (decision 107).
func rbStartChild(c *exec.Cmd, closers []*os.File) Integer {
	rbFlush()
	err := c.Start()
	for _, f := range closers {
		_ = f.Close()
	}
	if err != nil {
		panic(rbExecErr(err, c.Path))
	}
	ch := &rbChild{cmd: c, done: make(chan struct{})}
	rbChildrenMu.Lock()
	rbChildren[c.Process.Pid] = ch
	rbChildrenMu.Unlock()
	go func() {
		_ = c.Wait()
		close(ch.done)
	}()
	return Integer(c.Process.Pid)
}

// rbWait reaps pid (-1: the first child to finish), records $? and answers the pid.
func rbWait(pid int) Integer {
	rbChildrenMu.Lock()
	var ch *rbChild
	if pid >= 0 {
		ch = rbChildren[pid]
	} else {
		for p, c := range rbChildren { // any finished one, else any
			if ch == nil {
				pid, ch = p, c
			}
			select {
			case <-c.done:
				pid, ch = p, c
			default:
			}
		}
	}
	if ch != nil {
		delete(rbChildren, pid)
	}
	rbChildrenMu.Unlock()
	if ch == nil {
		panic(NewErrno_ECHILD(Ref(String("No child processes"))))
	}
	<-ch.done
	rbLastStatus.Store(rbStatusOf(ch.cmd))
	return Integer(pid)
}

// rbExec replaces the process with the command, as MRI's exec; stdout is flushed first.
func rbExec(cmd string, args []String) {
	c := rbCommand(cmd, args)
	if c.Err != nil {
		panic(NewErrno_ENOENT(Ref(String("No such file or directory - " + cmd))))
	}
	rbFlush()
	if err := syscall.Exec(c.Path, c.Args, os.Environ()); err != nil { //nolint:gosec // Kernel#exec: replacing the process with the program's command is the point
		panic(NewErrno_ENOENT(Ref(String("No such file or directory - " + cmd))))
	}
}

// rbRlimit reads Process.getrlimit's resource argument.
func rbRlimit(v any) int {
	names := map[string]int{"AS": syscall.RLIMIT_AS, "CORE": syscall.RLIMIT_CORE, "CPU": syscall.RLIMIT_CPU,
		"DATA": syscall.RLIMIT_DATA, "FSIZE": syscall.RLIMIT_FSIZE, "NOFILE": syscall.RLIMIT_NOFILE, "STACK": syscall.RLIMIT_STACK}
	switch r := rbUnbox(v).(type) {
	case Integer:
		return int(r)
	case Symbol, String:
		if n, ok := names[fmt.Sprint(r)]; ok {
			return n
		}
	}
	panic(NewArgumentError(Ref(String("invalid resource name: " + string(rbToS(v))))))
}

// rbPopen starts IO.popen's command with a pipe on its stdout ("r"), stdin ("w") or both ("r+"/"w+"); the rest stay the program's.
func rbPopen(cmd any, mode string, opts *Hash[Symbol, any]) *IO {
	m := strings.Map(func(r rune) rune {
		if r == 'b' || r == 't' {
			return -1
		}
		return r
	}, mode)
	read, write := m == "r" || m == "r+" || m == "w+", m == "w" || m == "r+" || m == "w+"
	if !read && !write {
		panic(NewArgumentError(Ref(String("invalid access mode " + mode))))
	}
	var args []any // spawn's arguments: [env,] program, its arguments (an Array command spreads; a String is one)
	switch v := rbUnbox(cmd).(type) {
	case String:
		args = []any{v}
	case Array_Any:
		args = v._ToAny().s
		if len(args) > 0 && int(opts.live) == 0 { // `IO.popen([cmd, ..., opts])`: trailing options inside the Array
			if h, ok := rbUnbox(args[len(args)-1]).(Hash_Any); ok {
				hh, o := h._ToAny(), NewHash[Symbol, any]()
				for k, hv := range rbHashPairs(hh) {
					if s, ok := rbUnbox(k).(Symbol); ok {
						Hash___Set(o, s, hv)
					}
				}
				args, opts = args[:len(args)-1], o
			}
		}
	default:
		panic(NewTypeError(Ref(String("no implicit conversion of " + rbClassName(cmd) + " into String"))))
	}
	var ours, theirs []*os.File // our pipe ends; theirs are the child's, closed in the parent once it starts
	pipe := func() (*os.File, *os.File) {
		r, w, err := os.Pipe()
		if err != nil {
			for _, f := range append(ours, theirs...) {
				_ = f.Close()
			}
			panic(rbSysErr(err, "rb_io_s_popen", ""))
		}
		return r, w
	}
	var rf, wf *os.File
	seed := map[int]*os.File{} // the pipes go in first, so err: [:child, :out] finds the read pipe
	if read {
		r, w := pipe()
		rf, seed[1] = r, w
		ours, theirs = append(ours, r), append(theirs, w)
	}
	if write {
		r, w := pipe()
		wf, seed[0] = w, r
		ours, theirs = append(ours, w), append(theirs, r)
	}
	var c *exec.Cmd
	func() {
		defer func() {
			if r := recover(); r != nil {
				for _, f := range append(ours, theirs...) {
					_ = f.Close()
				}
				panic(r)
			}
		}()
		var opened []*os.File
		c, opened = rbSpawnCmdSeed(args, opts, seed)
		theirs = append(theirs, opened...)
	}()
	rbFlush()
	err := c.Start()
	for _, f := range theirs {
		_ = f.Close()
	}
	if err != nil {
		for _, f := range ours {
			_ = f.Close()
		}
		panic(rbExecErr(err, c.Path))
	}
	return rbIONew(rf, wf, c)
}

// rbPopenReap waits for popen's child, its pipes already closed, and records $?.
func rbPopenReap(c *exec.Cmd) {
	_ = c.Wait()
	rbLastStatus.Store(rbStatusOf(c))
}

// rbLastStatusOpt is $?: the last child's status, nil before any.
func rbLastStatusOpt() **Process_Status {
	if st := rbLastStatus.Load(); st != nil {
		return &st
	}
	return nil
}

// rbSpawnFull is Process.spawn's general form (decisions 233, 591): env Hash, command forms, redirections and options.
// ponytail: other options (umask:, close_others:, an Integer fd key) are accepted and ignored.
func rbSpawnFull(args []any, opts *Hash[Symbol, any]) Integer {
	c, closers := rbSpawnCmd(args, opts)
	return rbStartChild(c, closers)
}

// rbSpawnCmd is the command rbSpawnFull and rbPopen start, not yet started; closers are the path redirections it opened, for the caller to close once the child holds its copies.
func rbSpawnCmd(args []any, opts *Hash[Symbol, any]) (c *exec.Cmd, closers []*os.File) {
	return rbSpawnCmdSeed(args, opts, nil)
}

// rbSpawnCmdSeed is rbSpawnCmd with the child's fds that seed already holds (popen's pipes), which redirections see.
func rbSpawnCmdSeed(args []any, opts *Hash[Symbol, any], seed map[int]*os.File) (c *exec.Cmd, closers []*os.File) {
	defer func() {
		if r := recover(); r != nil { // a later option failed: release what earlier ones opened
			for _, f := range closers {
				_ = f.Close()
			}
			panic(r)
		}
	}()
	var env map[string]any
	if len(args) > 0 {
		if h, ok := args[0].(Hash_Any); ok {
			env = map[string]any{}
			hh := h._ToAny()
			for k, hv := range rbHashPairs(hh) {
				name, v := string(rbToS(k)), rbUnbox(hv)
				rbNoNul(name)
				if strings.Contains(name, "=") {
					panic(NewArgumentError(Ref(String("environment name contains a equal : " + name))))
				}
				if s, ok := rbUnbox(v).(String); ok {
					rbNoNul(string(s))
				}
				env[name] = v
			}
			args = args[1:]
		}
	}
	var pairs [][2]any // the options in order: keyword ones, then a trailing Hash's (Symbol, Integer, IO, File or Array keys)
	if opts != nil {
		for k, hv := range rbHashPairs(opts) {
			pairs = append(pairs, [2]any{k, rbUnbox(hv)})
		}
	}
	if n := len(args); n > 1 {
		if h, ok := rbUnbox(args[n-1]).(Hash_Any); ok { // spawn's last Hash is its options, keywords or not
			args = args[:n-1]
			for k, hv := range rbHashPairs(h._ToAny()) {
				pairs = append(pairs, [2]any{rbUnbox(k), rbUnbox(hv)})
			}
		}
	}
	if len(args) == 0 {
		panic(NewArgumentError(Ref(String("wrong number of arguments (given 0, expected 1+)"))))
	}
	argv0 := ""
	rest := make([]String, 0, len(args)-1)
	for _, a := range args[1:] {
		rest = append(rest, rbToS(a))
	}
	switch first := rbUnbox(args[0]).(type) {
	case Array_Any:
		pair := first._ToAny().s
		if len(pair) != 2 {
			panic(NewArgumentError(Ref(String("wrong first argument"))))
		}
		argv0 = string(rbToS(pair[1]))
		rbNoNul(argv0)
		c = rbCommand(string(rbToS(pair[0])), rest)
		if len(rest) == 0 {
			c = exec.Command(string(rbToS(pair[0]))) //nolint:gosec // running the program's command is the point
		}
	default:
		c = rbCommand(string(rbToS(first)), rest)
	}
	if argv0 != "" {
		c.Args[0] = argv0
	}
	c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
	clean := false
	var redirs []rbRedir
	for _, kv := range pairs {
		k, v := kv[0], kv[1]
		if s, ok := k.(Symbol); ok && s != "in" && s != "out" && s != "err" {
			switch string(s) {
			case "chdir":
				c.Dir = string(rbToS(v))
			case "pgroup":
				if v != nil && v != Boolean(false) {
					c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
				}
			case "unsetenv_others", "close_others":
				if _, ok := v.(Boolean); !ok && v != nil {
					panic(NewArgumentError(Ref(String("expected true or false as " + string(s) + ": " + string(rbInspect(v))))))
				}
				if s == "unsetenv_others" {
					clean = rbTruthy(v)
				}
			}
			continue
		}
		redirs = append(redirs, rbRedir{fds: rbSpawnFds(k), v: v})
	}
	closers = rbSpawnRedirect(c, redirs, closers, seed)
	if env != nil || clean || c.Dir != "" { // chdir: too, since os/exec sets the child's PWD when c.Env is nil
		base := os.Environ()
		if clean {
			base = nil
		}
		vars := map[string]string{}
		var order []string
		for _, kv := range base {
			k, v, _ := strings.Cut(kv, "=")
			if _, seen := vars[k]; !seen {
				order = append(order, k)
			}
			vars[k] = v
		}
		for k, v := range env {
			if v == nil {
				delete(vars, k)
				continue
			}
			if _, seen := vars[k]; !seen {
				order = append(order, k)
			}
			vars[k] = string(rbToS(v))
		}
		c.Env = []string{}
		for _, k := range order {
			if v, ok := vars[k]; ok {
				c.Env = append(c.Env, k+"="+v)
			}
		}
	}
	return c, closers
}

// rbRedir is one spawn redirection: the child's fds and what they get.
type rbRedir struct {
	fds []int
	v   any
}

// rbSpawnFds reads a redirection key as MRI does: :in/:out/:err, a number, an IO (STDOUT, $stderr), a File, or an Array of those.
func rbSpawnFds(k any) []int {
	switch x := k.(type) {
	case Symbol:
		return []int{map[Symbol]int{"in": 0, "out": 1, "err": 2}[x]}
	case Integer:
		return []int{int(x)}
	case *IO:
		return []int{x.fd}
	case *File:
		return []int{rbFileFd(x.f)}
	case Array_Any:
		var fds []int
		for _, e := range x._ToAny().s {
			fds = append(fds, rbSpawnFds(rbUnbox(e))...)
		}
		return fds
	}
	panic(NewArgumentError(Ref(String("wrong exec option: " + string(rbInspect(k))))))
}

// rbSpawnRedirect: a value opens once for all of its key's fds; [:child, fd] resolves last, against the child's fds, as MRI's.
func rbSpawnRedirect(c *exec.Cmd, redirs []rbRedir, owned []*os.File, seed map[int]*os.File) []*os.File {
	got := map[int]*os.File{}
	for fd, f := range seed {
		got[fd] = f
	}
	var child []rbRedir
	for _, r := range redirs {
		if a, ok := r.v.(Array_Any); ok {
			if s := a._ToAny().s; len(s) == 2 && rbUnbox(s[0]) == Symbol("child") {
				child = append(child, r)
				continue
			}
		}
		f, own := rbSpawnFile(r.v, slices.Equal(r.fds, []int{0}))
		if own {
			owned = append(owned, f)
		}
		for _, fd := range r.fds {
			got[fd] = f
		}
	}
	for _, r := range child {
		from := rbSpawnFds(rbUnbox(r.v.(Array_Any)._ToAny().s[1]))[0]
		f, ok := got[from]
		if !ok {
			f = rbParentFd(from)
		}
		for _, fd := range r.fds {
			got[fd] = f
		}
	}
	for fd, f := range got { // fd 3 and up: ExtraFiles[fd-3], the gaps closed in the child
		switch {
		case fd == 0:
			c.Stdin = f
		case fd == 1:
			c.Stdout = f
		case fd == 2:
			c.Stderr = f
		case fd > 2:
			for len(c.ExtraFiles) <= fd-3 {
				c.ExtraFiles = append(c.ExtraFiles, nil)
			}
			c.ExtraFiles[fd-3] = f
		}
	}
	return owned
}

// rbParentFd is the program's own descriptor fd as a redirection's value (:out, 2).
func rbParentFd(fd int) *os.File {
	if fd >= 0 && fd <= 2 {
		return []*os.File{os.Stdin, os.Stdout, os.Stderr}[fd]
	}
	return nil
}

// rbSpawnFile: an IO/File passes its own fd, so the child shares its offset as in MRI; :close is /dev/null opened the other way, so the child's reads or writes fail with EBADF as on a closed fd.
func rbSpawnFile(v any, reading bool) (f *os.File, owned bool) {
	open := func(path string, flag, perm int) *os.File {
		f, err := os.OpenFile(path, flag, os.FileMode(perm)) //nolint:gosec // the program's own redirection
		if err != nil {
			panic(rbSysErr(err, "rb_sysopen", path))
		}
		return f
	}
	flag := os.O_WRONLY | os.O_CREATE | os.O_TRUNC
	if reading {
		flag = os.O_RDONLY
	}
	switch x := rbUnbox(v).(type) {
	case *IO:
		if reading && x.rf != nil {
			return x.rf, false
		}
		if !reading && x.wf != nil {
			return x.wf, false
		}
		return x.rbOSFile(), false
	case *File:
		if x.f == nil {
			panic(NewIOError(Ref[String]("closed stream")))
		}
		return x.f, false
	case String:
		return open(string(x), flag, 0o644), true
	case Array_Any:
		s := x._ToAny().s
		if len(s) < 1 || len(s) > 3 {
			break
		}
		perm := 0o644
		if len(s) > 1 {
			switch m := rbUnbox(s[1]).(type) {
			case Integer:
				flag = int(m)
			default:
				flag, _ = rbOpenAccess(string(rbToS(m)))
			}
		}
		if len(s) > 2 {
			perm = int(rbUnbox(s[2]).(Integer))
		}
		return open(string(rbToS(s[0])), flag, perm), true
	case Symbol:
		switch x {
		case "in", "out", "err":
			return rbParentFd(rbSpawnFds(x)[0]), false
		case "close":
			if reading {
				return open(os.DevNull, os.O_WRONLY, 0), true
			}
			return open(os.DevNull, os.O_RDONLY, 0), true
		}
	case Integer:
		if x <= 2 {
			return rbParentFd(int(x)), false
		}
		return os.NewFile(uintptr(rbDupFd(int(x))), ""), true
	case nil:
		return nil, false
	}
	panic(NewArgumentError(Ref(String("wrong exec redirect action"))))
}
