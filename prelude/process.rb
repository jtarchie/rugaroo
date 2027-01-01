# rbs_inline: enabled

# Process: clocks, pid and Status.
module Process
  # @go_type struct { pid int; code int; sig int; core bool }
  class Status < Object
    #: () -> Integer
    def pid = %x{ Integer(self.pid) }

    # nil for a child a signal ended, as MRI.
    #: () -> Integer?
    def exitstatus = %x{
      if self.sig != 0 {
        return rbOpt[Integer]{}
      }
      c := Integer(self.code)
      return rbSome(c)
    }

    #: () -> bool?
    def success? = %x{
      if self.sig != 0 {
        return nil
      }
      b := Boolean(self.code == 0)
      return &b
    }

    #: () -> bool
    def exited? = %x{ Boolean(self.sig == 0) }

    #: () -> bool
    def signaled? = %x{ Boolean(self.sig != 0) }

    #: () -> Integer?
    def termsig = %x{
      if self.sig == 0 {
        return rbOpt[Integer]{}
      }
      s := Integer(self.sig)
      return rbSome(s)
    }

    #: () -> bool
    def stopped? = false

    #: () -> Integer?
    def stopsig = nil

    #: () -> bool
    def coredump? = %x{ Boolean(self.core) }

    # The raw wait status: the signal number, or the exit code in the second byte.
    #: () -> Integer
    def to_i = %x{
      if self.sig != 0 {
        return Integer(self.sig)
      }
      return Integer(self.code << 8)
    }

    #: () -> String
    def to_s = %x{ return rbStatusString(self) }

    #: () -> String
    def inspect = "#<Process::Status: #{to_s}>"
  end

  # This platform's values, as MRI reports them; only these three clocks exist.
  CLOCK_REALTIME = 0 #: Integer
  CLOCK_MONOTONIC = __clock_monotonic #: Integer
  CLOCK_PROCESS_CPUTIME_ID = __clock_cputime #: Integer

  # getrlimit/setrlimit's resources, this platform's values (Go's syscall names these seven)
  RLIMIT_AS = __rlimit("AS") #: Integer
  RLIMIT_CORE = __rlimit("CORE") #: Integer
  RLIMIT_CPU = __rlimit("CPU") #: Integer
  RLIMIT_DATA = __rlimit("DATA") #: Integer
  RLIMIT_FSIZE = __rlimit("FSIZE") #: Integer
  RLIMIT_NOFILE = __rlimit("NOFILE") #: Integer
  RLIMIT_STACK = __rlimit("STACK") #: Integer
  RLIM_INFINITY = 9_223_372_036_854_775_807 #: Integer

  # wait's flag values; wait/waitpid take no flags argument (decision 107).
  WNOHANG = 1 #: Integer
  WUNTRACED = 2 #: Integer

  #: () -> Integer
  def self.__clock_monotonic = %x{ Integer(rbClockMonotonic) }

  #: () -> Integer
  def self.__clock_cputime = %x{ Integer(rbClockCPUTime) }

  # Seconds as a Float. The monotonic clock counts from process start (MRI's
  # from boot), so only differences mean anything, as in MRI. No unit
  # argument: :float_second only.
  #: (Integer) -> Float
  def self.clock_gettime(id) = %x{ return rbClockGettime(int(id)) }

  # With a unit (concurrent-ruby's monotonic_time): a Float for the :float_* units, an Integer for the others.
  #: (Integer, Symbol) -> untyped
  def self.__clock_gettime_2(id, unit) = %x{ return rbClockGettimeUnit(int(id), string(unit)) }

  # The same for a literal unit, which decides the class (literalTwin); a nil unit is :float_second.
  #: (Integer, Symbol) -> Integer
  def self.__clock_gettime_int(id, unit) = %x{ return rbClockGettimeUnit(int(id), string(unit)).(Integer) }

  #: (Integer, Symbol?) -> Float
  def self.__clock_gettime_float(id, unit) = %x{
    if unit == nil {
      return rbClockGettime(int(id))
    }
    return rbClockGettimeUnit(int(id), string(*unit)).(Float)
  }

  #: () -> Integer
  def self.pid = %x{ Integer(os.Getpid()) }

  #: () -> Integer
  def self.ppid = %x{ Integer(os.Getppid()) }

  # 0 for either argument is the calling process (decision 241).
  #: (Integer, Integer) -> Integer
  def self.setpgid(pid, pgid) = %x{
    if err := syscall.Setpgid(int(pid), int(pgid)); err != nil {
      panic(rbSysErr(err, "rb_proc_setpgid", ""))
    }
    return 0
  }

  #: () -> Integer
  def self.uid = %x{ Integer(os.Getuid()) }

  #: () -> Integer
  def self.euid = %x{ Integer(os.Geteuid()) }

  #: () -> Integer
  def self.gid = %x{ Integer(os.Getgid()) }

  #: () -> Integer
  def self.egid = %x{ Integer(os.Getegid()) }

  #: () -> Array[Integer]
  def self.groups = %x{
    gs, _ := os.Getgroups()
    out := make([]Integer, len(gs))
    for i, g := range gs {
      out[i] = Integer(g)
    }
    return &Array[Integer]{s: out}
  }

  #: () -> Integer
  def self.getpgrp = %x{ Integer(syscall.Getpgrp()) }

  #: (String) -> Integer
  def self.__rlimit(name) = %x{ Integer(rbRlimit(name)) }

  # resource: an Integer or a name (:NOFILE, "CORE").
  #: (untyped) -> [Integer, Integer]
  def self.getrlimit(resource) = %x{
    var lim syscall.Rlimit
    if err := syscall.Getrlimit(rbRlimit(resource), &lim); err != nil {
      panic(NewErrno_EINVAL(Ref(String("Invalid argument - getrlimit"))))
    }
    return Tuple2[Integer, Integer]{Integer(min(lim.Cur, math.MaxInt64)), Integer(min(lim.Max, math.MaxInt64))}
  }

  # setrlimit(resource, cur, max = cur): resource as getrlimit takes it, the limits Integers
  #: (untyped, untyped, ?untyped) -> nil
  def self.setrlimit(resource, cur, max = nil) = %x{
    lim := func(v any) uint64 {
      if n, ok := rbUnbox(v).(Integer); ok {
        return uint64(n)
      }
      panic(NewTypeError(Ref(String("no implicit conversion of " + rbClassName(v) + " into Integer"))))
    }
    l := syscall.Rlimit{Cur: lim(cur)}
    l.Max = l.Cur
    if max != nil {
      l.Max = lim(max)
    }
    if err := syscall.Setrlimit(rbRlimit(resource), &l); err != nil {
      panic(rbSysErr(err, "setrlimit", ""))
    }
  }

  # Process.spawn / wait / wait2 / waitpid (decision 107): a child started like
  # system's (decision 97's shell rule), reaped by wait, which sets $?.
  #: (String, *untyped) -> Integer
  def self.spawn(cmd, *args) = %x{ return rbSpawnFull(append([]any{cmd}, rest_...), nil) }

  # spawn's general form: an env Hash first, [program, argv0], options (decision 233). Calls whose first argument
  # is not a String reach it (decision 12's `__<name>_<class>`): Homebrew's SystemCommand#exec3.
  #: (Hash[untyped, untyped], *untyped) -> Integer
  def self.__spawn_hash(env, *args) = %x{ return rbSpawnFull(append([]any{env}, rest_...), nil) }

  #: (Array[untyped], *untyped) -> Integer
  def self.__spawn_array(cmd, *args) = %x{ return rbSpawnFull(append([]any{cmd}, rest_...), nil) }

  # A thread that reaps pid; its value is the child's Process::Status, its pid the child's.
  #: (Integer) -> Thread
  def self.detach(pid)
    t = Thread.new { __reap(pid) }
    t.__set_pid(pid)
    t
  end

  #: (Integer) -> Process::Status
  def self.__reap(pid)
    wait(pid)
    __status
  end

  # pid -1 (the default) reaps whichever child finishes first; Errno::ECHILD with none left.
  #: (?Integer) -> Integer
  def self.wait(pid = -1) = %x{ return rbWait(int(pid)) }

  #: (?Integer) -> Integer
  def self.waitpid(pid = -1) = wait(pid)

  #: (?Integer) -> [Integer, Process::Status]
  def self.wait2(pid = -1)
    reaped = wait(pid)
    [reaped, __status]
  end

  # waitall: wait2 for each child still unreaped, in the order they end
  #: () -> Array[[Integer, Process::Status]]
  def self.waitall
    out = [] #: Array[[Integer, Process::Status]]
    out << wait2 while __children?
    out
  end

  #: () -> bool
  def self.__children? = %x{
    rbChildrenMu.Lock()
    defer rbChildrenMu.Unlock()
    return Boolean(len(rbChildren) > 0)
  }

  #: () -> Process::Status
  def self.__status = %x{ return rbLastStatus.Load() }

  # Signals one process; MRI's return, the count signalled, is always 1 here.
  #: (untyped, Integer) -> Integer
  def self.kill(sig, pid) = %x{
    if err := syscall.Kill(int(pid), rbSignalArg(sig)); err != nil {
      panic(rbSysErr(err, "rb_f_kill", strconv.Itoa(int(pid))))
    }
    return 1
  }
end

# Kernel#system, backticks and $? (decision 97). Backticks and %x() in user
# code compile to __backtick; $? reads rbLastStatusOpt.
module Kernel
  private

  # Options are a trailing Hash, not `**`: redirection keys need not be Symbols (`[:out, :err] => log`; decision 591).
  #: (String, *untyped) -> bool?
  def system(cmd, *args) = %x{ return rbSystemFull(append([]any{cmd}, rest_...)) }

  #: (Hash[untyped, untyped], *untyped) -> bool?
  def __system_hash(env, *args) = %x{ return rbSystemFull(append([]any{env}, rest_...)) }

  #: (Array[untyped], *untyped) -> bool?
  def __system_array(cmd, *args) = %x{ return rbSystemFull(append([]any{cmd}, rest_...)) }

  #: (String) -> String
  def __backtick(cmd) = %x{ return rbBacktick(string(cmd)) }

  # Replaces the program with the command (decision 107); only a failure to start returns, as Errno::ENOENT.
  #: (String, *String) -> void
  def exec(cmd, *args) = %x{ rbExec(string(cmd), rest_) }
end

# Kernel#trap / Signal.trap (decision 100): a block runs on the signal
# goroutine when the signal arrives; "IGNORE", "DEFAULT" and "EXIT" work.
module Kernel
  private

  #: (untyped) { (Integer) -> void } -> String?
  def trap(sig) = %x{ return rbSetTrap(sig, blk, "") }

  #: (untyped, String) -> String?
  def __trap_2(sig, command) = %x{ return rbSetTrap(sig, nil, string(command)) }
end

module Signal
  #: (untyped) { (Integer) -> void } -> String?
  def self.trap(sig) = %x{ return rbSetTrap(sig, blk, "") }

  #: (untyped, String) -> String?
  def self.__trap_2(sig, command) = %x{ return rbSetTrap(sig, nil, string(command)) }

  # ponytail: rugaroo's signal table lacks platform extras (macOS EMT, INFO); add them per GOOS if a program lists them.
  #: () -> Hash[String, Integer]
  def self.list = %x{
    names := slices.Collect(maps.Keys(rbSignalNums))
    slices.SortFunc(names, func(a, b string) int {
      return cmp.Or(cmp.Compare(rbSignalNums[a], rbSignalNums[b]), cmp.Compare(a, b))
    })
    out := NewHash[String, Integer]()
    for _, n := range names {
      Hash_Op_idxSet(out, String(n), Integer(rbSignalNums[n]))
    }
    return out
  }

  #: (Integer) -> String?
  def self.signame(n) = %x{
    if n == 0 {
      return Ref(String("EXIT"))
    }
    if name := rbSignalName(syscall.Signal(n)); name != strconv.Itoa(int(n)) {
      return Ref(String(name))
    }
    return nil
  }
end
