# rbs_inline: enabled

require_relative "process"

module Process
  # @go_type struct { cmd *exec.Cmd; status *Process_Status; once sync.Once }
  class Waiter < Object
    #: () -> Integer
    def pid = %x{ Integer(self.cmd.Process.Pid) }

    #: () -> Process::Status
    def value = %x{ return rbOpen3Wait(self) }
  end
end

# Open3 runs its command as spawn does (decision 591 amends 67): env Hash, the shell rule, spawn's options and stdin_data:; popen3 is block-only (no finalizer to reap an unwaited process).
module Open3
  #: (String, *untyped) -> [String, Process::Status]
  def self.capture2(cmd, *args) = __c2(__cmd(cmd, args))

  #: (Hash[untyped, untyped], *untyped) -> [String, Process::Status]
  def self.__capture2_hash(env, *args) = __c2(__cmd(env, args))

  #: (Array[untyped], *untyped) -> [String, Process::Status]
  def self.__capture2_array(cmd, *args) = __c2(__cmd(cmd, args))

  #: (String, *untyped) -> [String, Process::Status]
  def self.capture2e(cmd, *args) = __c2e(__cmd(cmd, args))

  #: (Hash[untyped, untyped], *untyped) -> [String, Process::Status]
  def self.__capture2e_hash(env, *args) = __c2e(__cmd(env, args))

  #: (Array[untyped], *untyped) -> [String, Process::Status]
  def self.__capture2e_array(cmd, *args) = __c2e(__cmd(cmd, args))

  #: (String, *untyped) -> [String, String, Process::Status]
  def self.capture3(cmd, *args) = __c3(__cmd(cmd, args))

  #: (Hash[untyped, untyped], *untyped) -> [String, String, Process::Status]
  def self.__capture3_hash(env, *args) = __c3(__cmd(env, args))

  #: (Array[untyped], *untyped) -> [String, String, Process::Status]
  def self.__capture3_array(cmd, *args) = __c3(__cmd(cmd, args))

  #: [T] (String, *untyped) { (Open3::Writer, Open3::Reader, Open3::Reader, Process::Waiter) -> T } -> T
  def self.popen3(cmd, *args, &) = __p3(__cmd(cmd, args), &)

  #: [T] (Hash[untyped, untyped], *untyped) { (Open3::Writer, Open3::Reader, Open3::Reader, Process::Waiter) -> T } -> T
  def self.__popen3_hash(env, *args, &) = __p3(__cmd(env, args), &)

  #: (untyped, Array[untyped]) -> Array[untyped]
  def self.__cmd(first, rest) = [first] + rest

  #: (Array[untyped]) -> [String, Process::Status]
  def self.__c2(all) = %x{
    s, st := rbOpen3Capture2(all.s)
    return Tuple2[String, *Process_Status]{F0: s, F1: st}
  }

  #: (Array[untyped]) -> [String, Process::Status]
  def self.__c2e(all) = %x{
    s, st := rbOpen3Capture2e(all.s)
    return Tuple2[String, *Process_Status]{F0: s, F1: st}
  }

  #: (Array[untyped]) -> [String, String, Process::Status]
  def self.__c3(all) = %x{
    o, e, st := rbOpen3Capture3(all.s)
    return Tuple3[String, String, *Process_Status]{F0: o, F1: e, F2: st}
  }

  #: [T] (Array[untyped]) { (Open3::Writer, Open3::Reader, Open3::Reader, Process::Waiter) -> T } -> T
  def self.__p3(all) = %x{
    w, o, e, wt := rbOpen3Popen3Start(all.s)
    defer rbOpen3Popen3Close(w, o, e, wt)
    return blk(w, o, e, wt)
  }

  # @go_type struct { w io.WriteCloser; closed bool }
  class Writer < Object
    include IOWritable

    #: (untyped) -> Integer
    def write(x) = %x{
      if self.closed {
        panic(NewIOError(Ref[String]("closed stream")))
      }
      s := string(rbToS(x))
      _, err := self.w.Write([]byte(s))
      if err != nil {
        panic(NewIOError(Ref(String(err.Error()))))
      }
      return Integer(len(s))
    }

    #: () -> nil
    def close = %x{ rbOpen3CloseW(self) }

    #: () -> bool
    def closed? = %x{ Boolean(self.closed) }
  end

  # @go_type struct { r *bufio.Reader; c io.Closer; closed bool }
  class Reader < Object
    include IOReadable

    #: () -> String?
    def gets = %x{
      if self.closed {
        panic(NewIOError(Ref[String]("closed stream")))
      }
      line, err := self.r.ReadString('\\n')
      if line == "" && err != nil {
        return nil
      }
      s := String(line)
      return &s
    }

    #: () -> String
    def read = %x{
      if self.closed {
        panic(NewIOError(Ref[String]("closed stream")))
      }
      b, _ := io.ReadAll(self.r)
      return String(b)
    }

    #: () -> bool
    def eof? = %x{
      if self.closed {
        return true
      }
      _, err := self.r.Peek(1)
      return Boolean(err != nil)
    }

    #: () -> nil
    def close = %x{ rbOpen3CloseR(self) }

    #: () -> bool
    def closed? = %x{ Boolean(self.closed) }
  end
end
