# rbs_inline: enabled

# @go_type struct { mu sync.Mutex; buf []byte; pos int; lineno int; readOpen bool; writeOpen bool; canRead bool; canWrite bool; appendMode bool; oum *rbOpenURIMeta }
class StringIO < Object
  #: (?String, ?String) -> StringIO
  def self.new(s = "", mode = "r+") = %x{
    canRead, canWrite, appendMode, truncate := rbSioMode(mode)
    buf := []byte(string(s))
    if truncate {
      buf = []byte{}
    }
    return &StringIO{
      buf: buf, readOpen: canRead, writeOpen: canWrite,
      canRead: canRead, canWrite: canWrite, appendMode: appendMode,
    }
  }

  # open: new, and with a block, yields it, closes it after and answers the block's value
  #: [T] (?String, ?String) { (StringIO) -> T } -> T
  def self.open(s = "", mode = "r+")
    io = new(s, mode)
    begin
      yield io
    ensure
      io.close
    end
  end

  #: (?String, ?String) -> StringIO
  def self.__open_enum(s = "", mode = "r+") = new(s, mode)

  # Nothing is buffered, so sync is true whatever is stored, as in MRI.
  #: () -> bool
  def sync = true

  #: (bool) -> bool
  def sync=(on)
    __frozen_guard
    on
  end

  #: () -> self
  def flush = self

  #: () -> Integer
  def fsync = 0

  #: () -> bool
  def tty? = false

  #: () -> bool
  def isatty = false

  # ponytail: a String carries no encoding here (decision 136), so there is nothing to set: what is read stays the bytes
  # written, and reports UTF-8 where MRI reports ext. No external_encoding, which would have to answer it.
  #: (untyped, ?untyped) -> self
  def set_encoding(_ext, _intern = nil)
    __frozen_guard
    self
  end

  #: () -> String
  def string = %x{
    self.mu.Lock(); defer self.mu.Unlock() // MRI's GVL makes each call atomic; a goroutine per Thread needs a lock per object
    self.rbFrozenGuard()
    return String(self.buf)
  }

  #: (String) -> String
  def string=(s)
    %x{
    self.mu.Lock(); defer self.mu.Unlock()
    self.rbFrozenGuard()
    self.buf, self.pos, self.lineno = []byte(string(s)), 0, 0
    return s}
  end

  # write(a, b, ...): each in turn, the byte count summed (MRI 2.5+), as IOWritable's.
  #: (untyped, untyped) -> Integer
  def __write_2(a, b) = write(a) + write(b)

  #: (untyped, untyped, untyped) -> Integer
  def __write_3(a, b, c) = write(a) + write(b) + write(c)

  #: (untyped) -> Integer
  def write(x) = %x{
    self.mu.Lock(); defer self.mu.Unlock()
    self.rbFrozenGuard()
    self.rbWritable()
    s := string(rbToS(x))
    if self.appendMode {
      self.pos = len(self.buf)
    }
    if gap := self.pos - len(self.buf); gap > 0 {
      self.buf = append(self.buf, make([]byte, gap)...)
    }
    n := copy(self.buf[self.pos:], s)
    self.buf = append(self.buf, s[n:]...)
    self.pos += len(s)
    return Integer(len(s))
  }

  #: (untyped) -> StringIO
  def <<(x)
    write(x)
    self
  end

  #: (String, *untyped) -> nil
  def printf(fmt, *args)
    write(format(fmt, *args))
    nil
  end

  #: (*untyped) -> nil
  def print(*args)
    ofs = $, # joins the arguments, and $\ follows them, when the program set them (decision 414)
    first = true
    args.each do |a|
      write(ofs) if ofs && !first
      first = false
      write(a)
    end
    ors = $\
    write(ors) if ors
    nil
  end

  #: (*untyped) -> nil
  def puts(*args)
    if args.empty?
      write("\n")
      return nil
    end
    args.each do |a|
      case a
      when nil then write("\n")
      when Array then a.each { |e| puts(e) }
      else
        s = a.to_s
        write(s.end_with?("\n") ? s : s + "\n")
      end
    end
    nil
  end

  #: () -> String
  def read = %x{
    self.mu.Lock(); defer self.mu.Unlock()
    self.rbFrozenGuard()
    self.rbReadable()
    s := String(self.buf[min(self.pos, len(self.buf)):])
    self.pos = max(self.pos, len(self.buf))
    return s
  }

  # @binary
  #: (Integer) -> String?
  def __read_1(n) = %x{ // nil at EOF, as MRI's read(n)
    self.mu.Lock(); defer self.mu.Unlock()
    self.rbFrozenGuard()
    self.rbReadable()
    if self.pos >= len(self.buf) && n > 0 {
      return nil
    }
    end := min(self.pos+int(n), len(self.buf))
    s := String(self.buf[self.pos:end])
    self.pos = end
    return &s
  }

  # sysread/readpartial(n = nil): the rest for nil (an empty String at EOF), n bytes, or EOFError at EOF for n > 0
  #: (?untyped) -> String
  def sysread(n = nil) = %x{
    self.mu.Lock(); defer self.mu.Unlock()
    self.rbFrozenGuard()
    self.rbReadable()
    rest := self.buf[min(self.pos, len(self.buf)):]
    k := len(rest)
    switch x := rbUnbox(n).(type) {
    case nil:
    case Integer:
      if x < 0 {
        panic(NewArgumentError(Ref(String(fmt.Sprintf("negative length %d given", int(x))))))
      }
      if x == 0 {
        return String("")
      }
      if k == 0 {
        panic(NewEOFError(Ref(String("end of file reached"))))
      }
      k = min(k, int(x))
    default:
      panic(NewTypeError(Ref(String("no implicit conversion of " + rbClassName(n) + " into Integer"))))
    }
    self.pos = max(self.pos, len(self.buf)-len(rest)) + k
    return String(rest[:k])
  }

  #: (?untyped) -> String
  def readpartial(n = nil) = sysread(n)

  # read_nonblock: as readpartial; at the end, nil when exception: is false
  #: (Integer, ?exception: bool) -> String?
  def read_nonblock(n, exception: true)
    return nil if !exception && n.positive? && eof?

    sysread(n)
  end

  # reopen(): read-write again; reopen(string, mode) reads string (to_str) in mode (a String or File:: flags);
  # reopen(strio) takes another StringIO's content and modes. Position and line number go back to 0.
  #: (?untyped, ?untyped) -> StringIO
  def reopen(obj = nil, mode = nil) = %x{
    self.mu.Lock(); defer self.mu.Unlock()
    self.rbFrozenGuard()
    if other, ok := rbUnbox(obj).(*StringIO); ok {
      self.buf = slices.Clone(other.buf)
      self.readOpen, self.writeOpen, self.canRead, self.canWrite, self.appendMode = other.readOpen, other.writeOpen, other.canRead, other.canWrite, other.appendMode
      self.pos, self.lineno = 0, 0
      return self
    }
    canRead, canWrite, appendMode, truncate := true, true, false, false
    if mode != nil {
      canRead, canWrite, appendMode, truncate = rbSioMode(mode)
    }
    switch o := rbUnbox(obj).(type) {
    case nil:
    case String:
      self.buf = []byte(string(o))
    default:
      s, ok := rbImplicitConv[String](o)
      if !ok {
        panic(rbConvError(o, "String"))
      }
      self.buf = []byte(string(s))
    }
    if truncate {
      self.buf = self.buf[:0]
    }
    self.readOpen, self.writeOpen, self.canRead, self.canWrite, self.appendMode = canRead, canWrite, canRead, canWrite, appendMode
    self.pos, self.lineno = 0, 0
    return self
  }

  # gets(sep = $/, limit = nil, chomp: false): a nil sep reads the rest, "" is paragraph mode, an Integer alone is the
  # limit (in bytes, rounded up to a whole character); sep and limit take a String/nil and an Integer, not to_str/to_int
  #: (?untyped, ?untyped, ?chomp: bool) -> String?
  def gets(a = $/, b = nil, chomp: false) = %x{
    self.mu.Lock(); defer self.mu.Unlock()
    self.rbFrozenGuard()
    self.rbReadable()
    sep, all, limit := "\\n", false, -1
    sepArg := func(v any) {
      switch x := rbUnbox(v).(type) {
      case nil:
        all = true
      case String:
        sep = string(x)
      default:
        panic(NewTypeError(Ref(String("no implicit conversion of " + rbClassName(v) + " into String"))))
      }
    }
    limArg := func(v any) {
      switch x := rbUnbox(v).(type) {
      case nil:
      case Integer:
        limit = int(x)
      default:
        panic(NewTypeError(Ref(String("no implicit conversion of " + rbClassName(v) + " into Integer"))))
      }
    }
    if n, ok := rbUnbox(a).(Integer); ok && b == nil {
      limit = int(n)
    } else {
      sepArg(a)
      limArg(b)
    }
    if limit == 0 {
      return Ref(String(""))
    }
    if self.pos >= len(self.buf) {
      return nil
    }
    para := !all && sep == ""
    if para {
      for self.pos < len(self.buf) && self.buf[self.pos] == '\\n' {
        self.pos++
      }
      if self.pos >= len(self.buf) {
        return nil
      }
      sep = "\\n\\n"
    }
    rest := self.buf[self.pos:]
    n := len(rest)
    if !all {
      if i := bytes.Index(rest, []byte(sep)); i >= 0 {
        n = i + len(sep)
        for para && n < len(rest) && rest[n] == '\\n' { // the paragraph keeps the whole run of newlines
          n++
        }
      }
    }
    if limit > 0 && n > limit {
      n = limit
      for n < len(rest) && !utf8.RuneStart(rest[n]) {
        n++
      }
    }
    line := string(rest[:n])
    self.pos += n
    self.lineno++
    if bool(chomp) && !all {
      switch {
      case para:
        line = strings.TrimRight(line, "\\n")
      case sep == "\\n" && strings.HasSuffix(line, "\\n"): // a final "x\\r" keeps its \\r, as MRI
        line = strings.TrimSuffix(strings.TrimSuffix(line, "\\n"), "\\r")
      default:
        line = strings.TrimSuffix(line, sep)
      }
    }
    return Ref(String(line))
  }

  #: () -> String?
  def getc = %x{
    self.mu.Lock(); defer self.mu.Unlock()
    self.rbFrozenGuard()
    self.rbReadable()
    if self.pos >= len(self.buf) {
      return nil
    }
    _, n := utf8.DecodeRune(self.buf[self.pos:])
    s := String(self.buf[self.pos : self.pos+n])
    self.pos += n
    return &s
  }

  #: () -> Integer?
  def getbyte = %x{
    self.mu.Lock(); defer self.mu.Unlock()
    self.rbFrozenGuard()
    self.rbReadable()
    if self.pos >= len(self.buf) {
      return rbOpt[Integer]{}
    }
    b := Integer(self.buf[self.pos])
    self.pos++
    return rbSome(b)
  }

  #: (?untyped, ?untyped, ?chomp: bool) -> String
  def readline(a = $/, b = nil, chomp: false)
    line = gets(a, b, chomp: chomp)
    raise EOFError, "end of file reached" unless line

    line
  end

  #: () -> String
  def readchar
    c = getc
    raise EOFError, "end of file reached" unless c

    c
  end

  #: () -> Integer
  def readbyte
    b = getbyte
    raise EOFError, "end of file reached" unless b

    b
  end

  #: () { (Integer) -> void } -> void
  def each_byte
    while (b = getbyte)
      yield b
    end
  end

  #: () { (String) -> void } -> void
  def each_char
    while (c = getc)
      yield c
    end
  end

  #: () { (Integer) -> void } -> void
  def each_codepoint
    while (c = getc)
      yield c.ord
    end
  end

  #: (untyped) -> Integer
  def syswrite(x) = write(x)

  #: (untyped, ?exception: bool) -> Integer
  def write_nonblock(x, exception: true) = write(x)

  #: (untyped) -> nil
  def ungetc(c) = %x{ // replaces the last-read char's bytes at pos with c, or prepends c at pos 0
    self.mu.Lock(); defer self.mu.Unlock()
    self.rbFrozenGuard()
    self.rbReadable()
    var s string
    switch v := c.(type) {
    case nil:
      return
    case Integer:
      s = string(rune(v))
    default:
      s = string(rbToS(c))
    }
    if s == "" {
      return
    }
    start := self.pos
    if start > 0 {
      _, n := utf8.DecodeLastRune(self.buf[:start])
      start -= n
    }
    tail := append([]byte{}, self.buf[self.pos:]...)
    self.buf = append(self.buf[:start:start], append([]byte(s), tail...)...)
    self.pos = start
  }

  #: (untyped, untyped, String) -> void
  def __check_limit(a, b, name) = %x{
    if rbUnbox(a) == any(Integer(0)) || rbUnbox(b) == any(Integer(0)) {
      panic(NewArgumentError(Ref(String("invalid limit: 0 for " + string(name)))))
    }
  }

  # ungetbyte(b): the byte (an Integer's low 8 bits) put back before pos; nil puts back nothing
  #: (Integer?) -> nil
  def ungetbyte(b) = %x{
    self.mu.Lock(); defer self.mu.Unlock()
    self.rbFrozenGuard()
    self.rbReadable()
    if !b.ok {
      return
    }
    by := byte(b.v)
    if self.pos > 0 {
      self.pos--
      self.buf[self.pos] = by
      return
    }
    self.buf = append([]byte{by}, self.buf...)
  }

  #: (?untyped, ?untyped, ?chomp: bool) { (String) -> void } -> void
  def each_line(a = $/, b = nil, chomp: false)
    __check_limit(a, b, "each_line")

    while (line = gets(a, b, chomp: chomp))
      yield line
    end
  end

  #: (?untyped, ?untyped, ?chomp: bool) -> Enumerator[String]
  def __each_line_enum(a = $/, b = nil, chomp: false) = Enumerator.new { |y| each_line(a, b, chomp: chomp) { |line| y << line } }

  #: (?untyped, ?untyped, ?chomp: bool) -> Array[String]
  def readlines(a = $/, b = nil, chomp: false)
    __check_limit(a, b, "readlines")

    out = [] #: Array[String]
    while (line = gets(a, b, chomp: chomp))
      out << line
    end
    out
  end

  #: () -> bool
  def eof? = %x{
    self.mu.Lock(); defer self.mu.Unlock()
    self.rbFrozenGuard()
    self.rbReadable()
    return Boolean(self.pos >= len(self.buf))
  }

  #: () -> Integer
  def rewind = %x{
    self.mu.Lock(); defer self.mu.Unlock()
    self.rbFrozenGuard()
    self.pos, self.lineno = 0, 0
    return 0
  }

  #: () -> Integer
  def pos = %x{
    self.mu.Lock(); defer self.mu.Unlock()
    self.rbFrozenGuard()
    return Integer(self.pos)
  }

  #: (Integer) -> Integer
  def pos=(n)
    %x{
    self.mu.Lock(); defer self.mu.Unlock()
    self.rbFrozenGuard()
    if n < 0 {
      panic(NewErrno_EINVAL(Ref(String("Invalid argument"))))
    }
    self.pos = int(n)
    return n}
  end

  #: () -> Integer
  def lineno = %x{
    self.mu.Lock(); defer self.mu.Unlock()
    self.rbFrozenGuard()
    return Integer(self.lineno)
  }

  #: () -> Integer
  def size = %x{
    self.mu.Lock(); defer self.mu.Unlock()
    self.rbFrozenGuard()
    return Integer(len(self.buf))
  }

  #: () -> Integer
  def length = size

  #: (Integer, ?Integer) -> Integer
  def seek(offset, whence = IO::SEEK_SET) = %x{
    self.mu.Lock(); defer self.mu.Unlock()
    self.rbFrozenGuard()
    if !self.readOpen && !self.writeOpen {
      panic(NewIOError(Ref[String]("closed stream")))
    }
    var base int
    switch whence {
    case IO_SEEK_CUR:
      base = self.pos
    case IO_SEEK_END:
      base = len(self.buf)
    default:
      base = 0
    }
    n := base + int(offset)
    if n < 0 {
      panic(NewErrno_EINVAL(Ref(String("Invalid argument"))))
    }
    self.pos = n
    return Integer(0)
  }

  #: () -> Integer
  def tell = pos

  # MRI's copy shares the position and the contents, so it is the object itself here.
  # ponytail: `clone(freeze: true)` of an unfrozen one is not frozen; the upgrade is a struct of its own around the shared part.
  #: () -> untyped
  def _dup = %x{
    self.rbFrozenGuard()
    return self
  }

  # Bytes in, bytes out already: no transcoding to turn off.
  #: () -> StringIO
  def binmode
    __frozen_guard
    self
  end

  #: () -> nil
  def close = %x{
    self.mu.Lock(); defer self.mu.Unlock()
    self.rbFrozenGuard()
    self.readOpen, self.writeOpen = false, false
  }

  #: () -> bool
  def closed? = %x{
    self.mu.Lock(); defer self.mu.Unlock()
    self.rbFrozenGuard()
    return Boolean(!self.readOpen && !self.writeOpen)
  }

  #: () -> nil
  def close_read = %x{
    self.mu.Lock(); defer self.mu.Unlock()
    self.rbFrozenGuard()
    if !self.canRead {
      panic(NewIOError(Ref[String]("closing non-duplex IO for reading")))
    }
    self.readOpen = false
  }

  #: () -> bool
  def closed_read? = %x{
    self.mu.Lock(); defer self.mu.Unlock()
    self.rbFrozenGuard()
    return Boolean(!self.readOpen)
  }

  #: () -> bool
  def closed_write? = %x{
    self.mu.Lock(); defer self.mu.Unlock()
    self.rbFrozenGuard()
    return Boolean(!self.writeOpen)
  }

  #: () -> nil
  def close_write = %x{
    self.mu.Lock(); defer self.mu.Unlock()
    self.rbFrozenGuard()
    if !self.canWrite {
      panic(NewIOError(Ref[String]("closing non-duplex IO for writing")))
    }
    self.writeOpen = false
  }

  #: (Integer) -> Integer
  def truncate(newlen) = %x{
    self.mu.Lock(); defer self.mu.Unlock()
    self.rbFrozenGuard()
    self.rbWritable()
    if newlen < 0 {
      panic(NewErrno_EINVAL(Ref(String("Invalid argument - negative length"))))
    }
    n := int(newlen)
    switch {
    case n < len(self.buf):
      self.buf = self.buf[:n]
    case n > len(self.buf):
      self.buf = append(self.buf, make([]byte, n-len(self.buf))...)
    }
    return Integer(0)
  }
end
