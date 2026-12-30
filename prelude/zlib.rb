# rbs_inline: enabled

require_relative "stringio"

# Zlib: checksums, Deflate/Inflate, gzip, and GzipWriter/GzipReader. Loads only on a literal `require "zlib"` (decision 155).
module Zlib
  DEFAULT_COMPRESSION = -1 #: Integer
  NO_COMPRESSION = 0 #: Integer
  BEST_SPEED = 1 #: Integer
  BEST_COMPRESSION = 9 #: Integer

  #: (?String, ?Integer) -> Integer
  def self.crc32(str = "", crc = 0) = %x{ Integer(crc32.Update(uint32(crc), crc32.IEEETable, []byte(str))) }

  #: (?String, ?Integer) -> Integer
  def self.adler32(str = "", adler = 1) = %x{
    // hash/adler32 cannot resume from a value; this is its update loop
    s1, s2 := uint32(adler)&0xffff, uint32(adler)>>16
    for i := range len(str) {
      s1 = (s1 + uint32(str[i])) % 65521
      s2 = (s2 + s1) % 65521
    }
    return Integer(s2<<16 | s1)
  }

  class Error < StandardError; end

  class DataError < Error; end

  class BufError < Error; end

  class NeedDict < Error; end

  # A module, not MRI's class: GzipWriter/GzipReader dispatch dynamically instead of subclassing it.
  module GzipFile
    class Error < Zlib::Error; end
  end

  class Deflate < Object
    # @binary
    #: (String, ?Integer) -> String
    def self.deflate(str, level = Zlib::DEFAULT_COMPRESSION) = %x{
      var buf bytes.Buffer
      zw, err := zlib.NewWriterLevel(&buf, int(level))
      if err != nil {
        panic(NewArgumentError(Ref(String(err.Error()))))
      }
      _, _ = zw.Write([]byte(str))
      if err := zw.Close(); err != nil {
        panic(NewZlib_DataError(Ref(String(err.Error()))))
      }
      return String(buf.Bytes())
    }
  end

  # A streaming inflater: the input so far is decoded again on each call and what is new returned. After the
  # stream's end (or a nil chunk) further input passes through as it is, as MRI's.
  # @go_type struct { in []byte; given int; done bool; pending []byte; closed bool }
  class Inflate < Object
    #: (?Integer) -> Zlib::Inflate
    def self.new(_window_bits = 15) = %x{ return &Zlib_Inflate{} }

    # @binary
    #: (String?) -> String
    def inflate(str) = %x{
      self.rbFeed(str)
      out := self.pending
      self.pending = nil
      return String(out)
    }

    #: (String?) -> Zlib::Inflate
    def <<(str) = %x{
      self.rbFeed(str)
      return self
    }

    # @binary
    #: () -> String
    def finish = %x{
      self.rbFeed(nil)
      out := self.pending
      self.pending = nil
      return String(out)
    }

    #: () -> nil
    def close = %x{ self.closed = true }

    #: () -> bool
    def closed? = %x{ Boolean(self.closed) }

    #: () -> bool
    def finished? = %x{ Boolean(self.done) }

    #: (String) -> String
    def self.inflate(str) = %x{
      zr, err := zlib.NewReader(bytes.NewReader([]byte(str)))
      if err != nil {
        panic(rbZlibErr(err))
      }
      b, err := io.ReadAll(zr)
      if err != nil {
        panic(rbZlibErr(err))
      }
      return String(b)
    }
  end

  # @binary
  #: (String, ?Integer) -> String
  def self.deflate(str, level = Zlib::DEFAULT_COMPRESSION) = Deflate.deflate(str, level)

  #: (String) -> String
  def self.inflate(str) = Inflate.inflate(str)

  # @binary
  #: (String, ?Integer) -> String
  def self.gzip(str, level = Zlib::DEFAULT_COMPRESSION) = %x{
    var buf bytes.Buffer
    zw, err := gzip.NewWriterLevel(&buf, int(level))
    if err != nil {
      panic(NewArgumentError(Ref(String(err.Error()))))
    }
    _, _ = zw.Write([]byte(str))
    if err := zw.Close(); err != nil {
      panic(rbGzipErr(err))
    }
    return String(buf.Bytes())
  }

  #: (String) -> String
  def self.gunzip(str) = %x{
    zr, err := gzip.NewReader(bytes.NewReader([]byte(str)))
    if err != nil {
      panic(rbGzipErr(err))
    }
    b, err := io.ReadAll(zr)
    if err != nil {
      panic(rbGzipErr(err))
    }
    return String(b)
  }

  # @go_type struct { io any; gzw *gzip.Writer; buf *bytes.Buffer; closed bool }
  class GzipWriter < Object
    include IOWritable

    # wrap(io) { |gz| }: the block's value; the writer (and io) closed after it unless the block closed it
    #: (untyped, ?Integer) { (Zlib::GzipWriter) -> untyped } -> untyped
    def self.wrap(io, level = Zlib::DEFAULT_COMPRESSION)
      gz = new(io, level)
      begin
        yield gz
      ensure
        gz.close unless gz.closed?
      end
    end

    #: (untyped, ?Integer) -> GzipWriter
    def self.new(io, level = Zlib::DEFAULT_COMPRESSION) = %x{
      buf := &bytes.Buffer{}
      zw, err := gzip.NewWriterLevel(buf, int(level))
      if err != nil {
        panic(NewArgumentError(Ref(String(err.Error()))))
      }
      return &Zlib_GzipWriter{io: io, gzw: zw, buf: buf}
    }

    #: () -> untyped
    def __io = %x{ return self.io }

    #: (untyped) -> Integer
    def write(x) = %x{
      s := string(rbToS(x))
      n, err := self.gzw.Write([]byte(s))
      if err != nil {
        panic(rbGzipErr(err))
      }
      return Integer(n)
    }

    #: (untyped) -> GzipWriter
    def <<(x)
      write(x)
      self
    end

    #: () -> GzipWriter
    def flush = %x{
      if err := self.gzw.Flush(); err != nil {
        panic(rbGzipErr(err))
      }
      return self
    }

    #: () -> String
    def __finish_bytes = %x{
      if err := self.gzw.Close(); err != nil {
        panic(rbGzipErr(err))
      }
      return String(self.buf.Bytes())
    }

    #: () -> untyped
    # @dynamic
    def finish
      io = __io
      io.write(__finish_bytes) # leaves io open, so e.g. StringIO#string still reads afterwards
      io
    end

    #: () -> untyped
    # @dynamic
    def close
      io = finish
      __mark_closed
      io.close
      io
    end

    #: () -> void
    def __mark_closed = %x{ self.closed = true }

    #: () -> bool
    def closed? = %x{ Boolean(self.closed) }
  end

  # The decompressed bytes are read through a StringIO, whose readers GzipReader's are.
  # @go_type struct { io any; sio *StringIO; orig []byte }
  class GzipReader < Object
    include IOReadable

    # the encoding options are taken and ignored: a String holds bytes (decision 136)
    #: (untyped, ?external_encoding: untyped, ?internal_encoding: untyped, ?encoding: untyped) -> GzipReader
    # @dynamic
    def self.new(io, external_encoding: nil, internal_encoding: nil, encoding: nil)
      __from_raw(io, io.read)
    end

    #: (untyped, String) -> GzipReader
    def self.__from_raw(src, raw) = %x{
      zr, err := gzip.NewReader(bytes.NewReader([]byte(raw)))
      if err != nil {
        panic(rbGzipErr(err))
      }
      b, err := io.ReadAll(zr)
      if err != nil {
        panic(rbGzipErr(err))
      }
      return &Zlib_GzipReader{io: src, sio: &StringIO{buf: slices.Clone(b), readOpen: true}, orig: b}
    }

    #: () -> untyped
    def __io = %x{ return self.io }

    #: () -> StringIO
    def __sio = %x{ return self.sio }

    # read, read(nil): the rest; read(n): n bytes, nil at the end (but "" for 0)
    #: (?Integer?) -> String?
    def read(n = nil)
      return __sio.read if n.nil?
      raise ArgumentError, "negative length #{n} given" if n.negative?

      __sio.read(n)
    end

    #: (Integer) -> String
    def readpartial(n) = __sio.readpartial(n)

    #: (?untyped, ?untyped, ?chomp: bool) -> String?
    def gets(a = $/, b = nil, chomp: false) = __sio.gets(a, b, chomp: chomp)

    #: (?untyped, ?untyped, ?chomp: bool) -> String
    def readline(a = $/, b = nil, chomp: false) = __sio.readline(a, b, chomp: chomp)

    #: (?untyped, ?untyped, ?chomp: bool) -> Array[String]
    def readlines(a = $/, b = nil, chomp: false) = __sio.readlines(a, b, chomp: chomp)

    #: (?untyped, ?untyped, ?chomp: bool) { (String) -> void } -> void
    def each_line(a = $/, b = nil, chomp: false)
      while (line = __sio.gets(a, b, chomp: chomp))
        yield line
      end
    end

    #: (?untyped, ?untyped, ?chomp: bool) { (String) -> void } -> void
    def each(a = $/, b = nil, chomp: false)
      while (line = __sio.gets(a, b, chomp: chomp))
        yield line
      end
    end

    #: (?untyped, ?untyped, ?chomp: bool) -> Enumerator[String]
    def __each_line_enum(a = $/, b = nil, chomp: false) = Enumerator.new { |y| each_line(a, b, chomp: chomp) { |line| y << line } }

    #: (?untyped, ?untyped, ?chomp: bool) -> Enumerator[String]
    def __each_enum(a = $/, b = nil, chomp: false) = Enumerator.new { |y| each_line(a, b, chomp: chomp) { |line| y << line } }

    #: () -> String?
    def getc = __sio.getc

    #: () -> Integer?
    def getbyte = __sio.getbyte

    #: () -> String
    def readchar = __sio.readchar

    #: () -> Integer
    def readbyte = __sio.readbyte

    #: () { (Integer) -> void } -> void
    def each_byte
      while (b = __sio.getbyte)
        yield b
      end
    end

    #: () { (String) -> void } -> void
    def each_char
      while (c = __sio.getc)
        yield c
      end
    end

    # ungetc/ungetbyte push back in front of pos; the decompressed bytes read before stay as they were
    #: (untyped) -> nil
    def ungetc(c) = %x{
      var s string
      switch v := rbUnbox(c).(type) {
      case nil:
        return
      case Integer:
        s = string(rune(v))
      default:
        s = string(rbToS(c))
      }
      self.rbUnread([]byte(s))
    }

    #: (Integer?) -> nil
    def ungetbyte(b) = %x{
      if b.ok {
        self.rbUnread([]byte{byte(b.v)})
      }
    }

    #: () -> bool
    def eof? = __sio.eof?

    #: () -> bool
    def eof = __sio.eof?

    #: () -> Integer
    def pos = __sio.pos

    #: () -> Integer
    def tell = __sio.pos

    #: () -> Integer
    def lineno = __sio.lineno

    # rewind: back to the first byte, dropping what ungetc/ungetbyte pushed back
    #: () -> Integer
    def rewind = %x{
      s := self.sio
      s.mu.Lock(); defer s.mu.Unlock()
      s.buf, s.pos, s.lineno = slices.Clone(self.orig), 0, 0
      return 0
    }

    #: () -> untyped
    # @dynamic
    def close
      io = __io
      io.close
      io
    end
  end
end
