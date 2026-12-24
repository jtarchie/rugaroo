//go:build rugaroo_prelude

package prelude

import (
	"bufio"
	"bytes"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"strings"
)

// rbOpen3Cmd is spawn's command (decision 591: env Hash, the shell rule, redirections), with Open3's stdin_data: taken out; Open3's own options are ignored there.
func rbOpen3Cmd(args []any) (c *exec.Cmd, closers []*os.File, stdin *string) {
	if n := len(args); n > 1 {
		if h, ok := rbUnbox(args[n-1]).(Hash_Any); ok {
			for k, v := range rbHashPairs(h._ToAny()) {
				if rbUnbox(k) == Symbol("stdin_data") {
					s := string(rbToS(rbUnbox(v)))
					stdin = &s
				}
			}
		}
	}
	c, closers = rbSpawnCmd(args, nil)
	if c.Stdin == os.Stdin { // MRI's capture* hand the child a pipe closed at once (or fed stdin_data), never the program's stdin
		data := ""
		if stdin != nil {
			data = *stdin
		}
		c.Stdin = strings.NewReader(data)
	}
	return c, closers, stdin
}

// rbOpen3Close closes the parent's copies of a finished child's redirections.
func rbOpen3Close(closers []*os.File) {
	for _, f := range closers {
		_ = f.Close()
	}
}

// rbExecErr maps a failed-to-start command to MRI's Errno message shape ("<strerror> - <cmd>", unlike rbSysErr's File errors).
func rbExecErr(err error, name string) any {
	switch {
	case name == "", errors.Is(err, exec.ErrNotFound), errors.Is(err, fs.ErrNotExist): // Go's "exec: no command" for ""
		return NewErrno_ENOENT(Ref(String("No such file or directory - " + name)))
	case errors.Is(err, fs.ErrPermission):
		return NewErrno_EACCES(Ref(String("Permission denied - " + name)))
	}
	return NewIOError(Ref(String(err.Error())))
}

// rbOpen3Run raises Errno only on a start failure; a nonzero exit is a normal Process::Status.
func rbOpen3Run(c *exec.Cmd, closers []*os.File) *Process_Status {
	rbFlush()
	err := c.Run()
	rbOpen3Close(closers)
	if c.ProcessState == nil {
		panic(rbExecErr(err, c.Path))
	}
	return rbStatusOf(c)
}

// rbOpen3Capture2 is Open3.capture2; the child's stderr stays the program's, as MRI's.
func rbOpen3Capture2(args []any) (String, *Process_Status) {
	c, closers, _ := rbOpen3Cmd(args)
	var out bytes.Buffer
	c.Stdout = &out
	st := rbOpen3Run(c, closers)
	return String(out.String()), st
}

// rbOpen3Capture2e is Open3.capture2e; one writer for both keeps MRI's dup2 interleaving.
func rbOpen3Capture2e(args []any) (String, *Process_Status) {
	c, closers, _ := rbOpen3Cmd(args)
	var out bytes.Buffer
	c.Stdout, c.Stderr = &out, &out
	st := rbOpen3Run(c, closers)
	return String(out.String()), st
}

// rbOpen3Capture3 is Open3.capture3.
func rbOpen3Capture3(args []any) (String, String, *Process_Status) {
	c, closers, _ := rbOpen3Cmd(args)
	var out, errOut bytes.Buffer
	c.Stdout, c.Stderr = &out, &errOut
	st := rbOpen3Run(c, closers)
	return String(out.String()), String(errOut.String()), st
}

// rbOpen3CloseW closes an Open3::Writer's pipe once.
func rbOpen3CloseW(w *Open3_Writer) {
	if w.closed {
		return
	}
	w.closed = true
	_ = w.w.Close()
}

// rbOpen3CloseR closes an Open3::Reader's pipe once.
func rbOpen3CloseR(r *Open3_Reader) {
	if r.closed {
		return
	}
	r.closed = true
	_ = r.c.Close()
}

// rbOpen3Wait memoizes Wait: wait_thr.value may run inside the block, from popen3's own cleanup and from other threads, but a *exec.Cmd waits only once.
func rbOpen3Wait(w *Process_Waiter) *Process_Status {
	w.once.Do(func() {
		_ = w.cmd.Wait()
		w.status = rbStatusOf(w.cmd)
	})
	return w.status
}

// rbOpen3Popen3Start spawns the command with piped stdin/stdout/stderr (no shell).
func rbOpen3Popen3Start(args []any) (*Open3_Writer, *Open3_Reader, *Open3_Reader, *Process_Waiter) {
	c, closers, _ := rbOpen3Cmd(args)
	defer rbOpen3Close(closers)
	c.Stdin, c.Stdout, c.Stderr = nil, nil, nil // the pipes replace them
	stdin, err := c.StdinPipe()
	if err != nil {
		panic(NewIOError(Ref(String(err.Error()))))
	}
	stdout, err := c.StdoutPipe()
	if err != nil {
		panic(NewIOError(Ref(String(err.Error()))))
	}
	stderr, err := c.StderrPipe()
	if err != nil {
		panic(NewIOError(Ref(String(err.Error()))))
	}
	rbFlush()
	if err := c.Start(); err != nil {
		panic(rbExecErr(err, c.Path))
	}
	w := &Open3_Writer{w: stdin}
	o := &Open3_Reader{r: bufio.NewReader(stdout), c: stdout}
	e := &Open3_Reader{r: bufio.NewReader(stderr), c: stderr}
	wt := &Process_Waiter{cmd: c}
	return w, o, e, wt
}

// rbOpen3Popen3Close is popen3's ensure: close the pipes (a no-op for ones the block already closed) and reap the process.
func rbOpen3Popen3Close(w *Open3_Writer, o, e *Open3_Reader, wt *Process_Waiter) {
	rbOpen3CloseW(w)
	rbOpen3CloseR(o)
	rbOpen3CloseR(e)
	rbOpen3Wait(wt)
}
