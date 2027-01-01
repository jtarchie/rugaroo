# rbs_inline: enabled

# @go_type struct { f *os.File; r *bufio.Reader; w *bufio.Writer; path string; sync bool; lineno int; enc rbIOEnc; conv func(string) string; oflag int }
class File < Object
  include IOWritable
  include IOReadable

  # The open flags, lock and fnmatch constants, which IO has too.
  module Constants
    #: (Integer) -> Integer
    def self.__o(bit) = %x{
      v := []int{syscall.O_RDONLY, syscall.O_WRONLY, syscall.O_RDWR, syscall.O_CREAT, syscall.O_EXCL, syscall.O_TRUNC, syscall.O_APPEND, syscall.O_NONBLOCK, syscall.O_NOCTTY, syscall.O_SYNC, syscall.O_NOFOLLOW, syscall.O_DSYNC}
      return Integer(v[bit])
    }

    RDONLY = Constants.__o(0) #: Integer
    WRONLY = Constants.__o(1) #: Integer
    RDWR = Constants.__o(2) #: Integer
    CREAT = Constants.__o(3) #: Integer
    EXCL = Constants.__o(4) #: Integer
    TRUNC = Constants.__o(5) #: Integer
    APPEND = Constants.__o(6) #: Integer
    NONBLOCK = Constants.__o(7) #: Integer
    NOCTTY = Constants.__o(8) #: Integer
    SYNC = Constants.__o(9) #: Integer
    NOFOLLOW = Constants.__o(10) #: Integer
    DSYNC = Constants.__o(11) #: Integer
    BINARY = 0 #: Integer
    SHARE_DELETE = 0 #: Integer
    LOCK_SH = 1 #: Integer
    LOCK_EX = 2 #: Integer
    LOCK_NB = 4 #: Integer
    LOCK_UN = 8 #: Integer
    FNM_NOESCAPE = 1 #: Integer
    FNM_PATHNAME = 2 #: Integer
    FNM_DOTMATCH = 4 #: Integer
    FNM_CASEFOLD = 8 #: Integer
    FNM_EXTGLOB = 16 #: Integer
    FNM_SYSCASE = 0 #: Integer
    FNM_SHORTNAME = 0 #: Integer
    NULL = "/dev/null" #: String
  end

  include File::Constants

  SEEK_SET = 0 #: Integer
  SEEK_CUR = 1 #: Integer
  SEEK_END = 2 #: Integer

  # Modes "r", "w", "a", their "+" forms, "b", and ":ext[:int]" encodings (decision 136); failures raise MRI's Errno classes (decision 62).
  # MRI's forms: mode a String, Integer flags or the `mode:` keyword; perm for a created file; `flags:` or'd in.
  # ponytail: other options (binmode:, newline:, encoding: but for its `bom|`) are accepted and ignored; honor them when a program needs one.
  #: (String, ?(String | Integer | nil), ?Integer?, **untyped) -> File
  def self.new(path, mode = nil, perm = nil, **opts)
    m = mode.nil? ? opts.fetch(:mode, "r") : mode
    raise ArgumentError, "newline decorator with binary mode" if opts[:newline] && (opts[:binmode] || (m.is_a?(String) && m.split(":").first.to_s.include?("b")))

    extra = __int(opts.fetch(:flags, 0))
    f = m.is_a?(Integer) ? __new_flags(path, m | extra, perm || 0o666) : __new_mode(path, m.to_s, extra, perm || 0o666)
    f.__skip_bom if __bom?(opts[:encoding])
    f
  end

  # mode with an `encoding: "ext:int"` in it, as `"r:ext:int"`, which converts; an external encoding alone keeps the bytes.
  #: (String, untyped) -> String
  def self.__mode_enc(mode, enc) = enc.is_a?(String) && enc.include?(":") ? "#{mode}:#{enc}" : mode

  # Whether an `encoding:` or a `mode:` asks to skip the mark: "bom|utf-8", "r:BOM|UTF-8".
  #: (untyped) -> bool
  def self.__bom?(enc) = %x{
    s, ok := rbUnbox(enc).(String)
    return Boolean(ok && strings.Contains(strings.ToUpper(string(s)), "BOM|"))
  }

  # ponytail: UTF-8's mark only; a UTF-16 or UTF-32 one would name the encoding to convert from
  #: () -> void
  def __skip_bom = %x{
    if self.r != nil {
      if head, _ := self.r.Peek(3); string(head) == rbUTF8BOM {
        _, _ = self.r.Discard(3)
      }
    }
  }

  # The mark's size at the start of the file at path, 0 when it has none or cannot be read.
  #: (String) -> Integer
  def self.__bom_size(path) = %x{
    f, err := os.Open(string(path))
    if err != nil {
      return 0
    }
    defer f.Close()
    var head [3]byte
    if n, _ := io.ReadFull(f, head[:]); n == 3 && string(head[:]) == rbUTF8BOM {
      return 3
    }
    return 0
  }

  #: (untyped) -> Integer
  def self.__int(x) = %x{ return rbAs[Integer](x, "Integer") }

  # Integer open flags, as MRI's rb_sysopen; reading and writing follow the access bits.
  #: (String, Integer, Integer) -> File
  def self.__new_flags(path, flag, perm) = %x{
    f, err := os.OpenFile(string(path), int(flag), os.FileMode(perm)) //nolint:gosec // the program's own flags and perm
    if err != nil {
      panic(rbSysErr(err, "rb_sysopen", string(path)))
    }
    out := &File{f: f, path: string(path), oflag: int(flag)}
    acc := int(flag) & (syscall.O_RDONLY | syscall.O_WRONLY | syscall.O_RDWR)
    if acc != syscall.O_WRONLY {
      out.r = bufio.NewReader(f)
    }
    if acc != syscall.O_RDONLY {
      out.w = bufio.NewWriter(f)
    }
    return out
  }

  #: (String, String, Integer, Integer) -> File
  def self.__new_mode(path, mode, extra, perm) = %x{
    flags := map[string]int{
      "r": os.O_RDONLY, "r+": os.O_RDWR,
      "w": os.O_WRONLY | os.O_CREATE | os.O_TRUNC, "w+": os.O_RDWR | os.O_CREATE | os.O_TRUNC,
      "a": os.O_WRONLY | os.O_CREATE | os.O_APPEND, "a+": os.O_RDWR | os.O_CREATE | os.O_APPEND,
    }
    access, spec, _ := strings.Cut(string(mode), ":")
    bin := strings.ContainsRune(access, 'b')
    access = rbBareMode(access)
    excl := strings.HasPrefix(access, "w") && strings.HasSuffix(access, "x") // "wx": O_EXCL, only with w
    if excl {
      access = strings.TrimSuffix(access, "x")
    }
    flag, ok := flags[access]
    if !ok {
      panic(NewArgumentError(Ref("invalid access mode " + mode)))
    }
    if excl {
      flag |= os.O_EXCL
    }
    var withEnc func(*File)
    if spec != "" {
      hook := rbFileEncHook.Load()
      if hook == nil {
        panic(NewNotImplementedError(Ref(String("rugaroo: a File mode naming encodings must be passed to File.open, File.new or CSV.open directly (decision 136)"))))
      }
      withEnc = (*hook)(access, spec, bin)
    }
    f, err := os.OpenFile(string(path), flag|int(extra), os.FileMode(perm)) //nolint:gosec // MRI's mode; the umask applies
    if err != nil {
      panic(rbSysErr(err, "rb_sysopen", string(path)))
    }
    out := &File{f: f, path: string(path), oflag: flag | int(extra)}
    if bin {
      out.enc = rbIOEnc{ext: "ASCII-8BIT", bin: true}
    }
    if access != "w" && access != "a" {
      out.r = bufio.NewReader(f)
    }
    if access != "r" {
      out.w = bufio.NewWriter(f)
    }
    if withEnc != nil {
      withEnc(out)
    }
    return out
  }

  SEPARATOR = "/" #: String
  ALT_SEPARATOR = nil #: String?
  PATH_SEPARATOR = ":" #: String

  # Blockless File.open is File.new (decision 12's `__<name>_enum` stands for "no block").
  #: (String, ?(String | Integer | nil), ?Integer?, **untyped) -> File
  def self.__open_enum(path, mode = nil, perm = nil, **opts) = File.new(path, mode, perm, **opts)

  #: (String) -> Time
  def self.mtime(path) = %x{
    fi, err := os.Stat(string(path))
    if err != nil {
      panic(rbSysErr(err, "rb_file_s_mtime", string(path)))
    }
    return &Time{t: fi.ModTime()}
  }

  #: (String) -> Time
  def self.atime(path) = %x{
    fi, err := os.Stat(string(path))
    if err != nil {
      panic(rbSysErr(err, "rb_file_s_atime", string(path)))
    }
    return &Time{t: rbAtime(fi)}
  }

  # The permission bits when others may write, else nil.
  #: (String) -> Integer?
  def self.world_writable?(path) = %x{
    fi, err := os.Stat(string(path))
    if err != nil || fi.Mode().Perm()&0o002 == 0 {
      return rbOpt[Integer]{}
    }
    v := Integer(fi.Mode().Perm())
    return rbSome(v)
  }

  #: (String) -> Time
  def self.ctime(path) = %x{
    fi, err := os.Stat(string(path))
    if err != nil {
      panic(rbSysErr(err, "rb_file_s_ctime", string(path)))
    }
    return &Time{t: rbCtime(fi)}
  }

  # Sets access and modification times; the count of paths, as MRI's.
  #: (Time, Time, *String) -> Integer
  def self.utime(atime, mtime, *paths) = %x{
    for _, p := range rest_ {
      if err := os.Chtimes(string(p), atime.t, mtime.t); err != nil {
        panic(rbSysErr(err, "rb_file_s_utime", string(p)))
      }
    }
    return Integer(len(rest_))
  }

  #: (String) -> File::Stat
  def self.stat(path) = %x{
    fi, err := os.Stat(string(path))
    if err != nil {
      panic(rbSysErr(err, "rb_file_s_stat", string(path)))
    }
    return &File_Stat{fi: fi}
  }

  #: [T] (String, ?(String | Integer | nil), ?Integer?, **untyped) { (File) -> T } -> T
  def self.open(path, mode = nil, perm = nil, **opts)
    f = File.new(path, mode, perm, **opts)
    begin
      yield f
    ensure
      f.close
    end
  end

  # read(path, length, offset): at most length bytes from offset ("" past the end, where MRI answers nil: ponytail, a String? result would make every File.read optional);
  # Strings are bytes without a tag (decision 136), so encoding: "ext:int" transcodes and an external one alone keeps the bytes; mode: is checked only.
  #: (String, ?Integer?, ?Integer?, **untyped) -> String
  def self.read(path, length = nil, offset = nil, **opts)
    raise ArgumentError, "negative offset #{offset} given" if offset && offset < 0
    raise ArgumentError, "negative length #{length} given" if length && length < 0

    mode = opts[:mode]
    raise IOError, "not opened for reading" if !opts.key?(:open_args) && mode.is_a?(String) && mode.start_with?("w", "a") && !mode.include?("+")

    enc = opts[:encoding]
    from = offset || (__bom?(enc) || __bom?(mode) ? __bom_size(path) : 0)
    data = length.nil? && from == 0 && offset.nil? ? __read_all(path) : __read_at(path, length || -1, from)
    if enc.is_a?(String) && enc.include?(":")
      ext, int = enc.split(":", 2)
      return data.encode(int.to_s, ext.to_s.delete_prefix("BOM|").delete_prefix("bom|"))
    end
    data
  end

  #: (String, Integer, Integer) -> String
  def self.__read_at(path, length, offset) = %x{
    if length < -1 {
      panic(NewArgumentError(Ref(String(fmt.Sprintf("negative length %d given", length)))))
    }
    f, err := os.Open(string(path))
    if err != nil {
      panic(rbSysErr(err, "rb_sysopen", string(path)))
    }
    defer f.Close()
    if offset < 0 {
      panic(rbSysErr(syscall.EINVAL, "rb_io_seek", string(path)))
    }
    if _, err = f.Seek(int64(offset), io.SeekStart); err != nil {
      panic(rbSysErr(err, "rb_io_seek", string(path)))
    }
    var b []byte
    if length < 0 {
      b, _ = io.ReadAll(f)
    } else {
      b = make([]byte, length)
      n, _ := io.ReadFull(f, b)
      b = b[:n]
    }
    return String(b)
  }

  #: (String) -> String
  def self.__read_all(path) = %x{
    b, err := os.ReadFile(string(path))
    if err != nil {
      fn := "rb_sysopen"
      if errors.Is(err, syscall.EISDIR) {
        fn = "io_fread"
      }
      panic(rbSysErr(err, fn, string(path)))
    }
    return String(b)
  }

  #: (String, untyped) -> Integer
  def self.write(path, data) = %x{
    s := string(rbToS(data))
    err := os.WriteFile(string(path), []byte(s), 0o666) //nolint:gosec // MRI's mode; the umask applies
    if err != nil {
      panic(rbSysErr(err, "rb_sysopen", string(path)))
    }
    return Integer(len(s))
  }

  # write and binwrite given an offset or keywords (renamedCall; decision 638): an offset alone keeps the rest of the file.
  #: (String, untyped, ?Integer?, ?mode: (String | Integer | nil), ?perm: Integer?, **untyped) -> Integer
  def self.__write_opts(path, data, offset = nil, mode: nil, perm: nil, **opts)
    mode = File::WRONLY | File::CREAT if mode.nil? && !offset.nil?
    f = File.new(path, mode || "w", perm, **opts)
    begin
      f.seek(offset) unless offset.nil?
      f.write(data)
    ensure
      f.close
    end
  end

  # @binary
  #: (String) -> String
  def self.binread(path) = read(path)

  #: (String | File | IO, String | File | IO, ?Integer?, ?Integer?) -> Integer
  def self.copy_stream(src, dst, copy_length = nil, src_offset = nil) = IO.copy_stream(src, dst, copy_length, src_offset)

  #: (String, untyped) -> Integer
  def self.binwrite(path, data) = write(path, data)

  # a block is taken and ignored, as MRI's
  #: (String, ?untyped, ?untyped, ?chomp: bool, ?mode: String, ?encoding: untyped) ?{ (String) -> untyped } -> Array[String]
  def self.readlines(path, a = $/, b = nil, chomp: false, mode: "r", encoding: nil)
    f = File.new(path, __mode_enc(mode, encoding), encoding: encoding)
    begin
      f.readlines(a, b, chomp: chomp)
    ensure
      f.close
    end
  end

  #: (?untyped, ?untyped, ?chomp: bool) -> Array[String]
  def readlines(a = $/, b = nil, chomp: false)
    out = [] #: Array[String]
    while (line = __gets_any(a, b, chomp, "readlines"))
      out << line
    end
    out
  end

  # foreach(path, sep = $/, limit = nil, chomp: false, mode: "r"), as File#gets reads (sep a String or nil, limit an
  # Integer; a lone Integer is the limit); a limit of 0 is MRI's ArgumentError
  #: (String, ?untyped, ?untyped, ?chomp: bool, ?mode: String, ?encoding: untyped) { (String) -> untyped } -> nil
  def self.foreach(path, a = $/, b = nil, chomp: false, mode: "r", encoding: nil)
    f = File.new(path, __mode_enc(mode, encoding), encoding: encoding)
    begin
      while (line = f.__gets_any(a, b, chomp))
        yield line
      end
    ensure
      f.close
    end
    nil
  end

  #: (String, ?untyped, ?untyped, ?chomp: bool, ?mode: String, ?encoding: untyped) -> Enumerator[String]
  def self.__foreach_enum(path, a = $/, b = nil, chomp: false, mode: "r", encoding: nil)
    Enumerator.new { |y| foreach(path, a, b, chomp: chomp, mode: mode, encoding: encoding) { |line| y << line } }
  end

  #: (String) -> bool
  def self.exist?(path) = %x{
    _, err := os.Stat(string(path))
    return Boolean(err == nil)
  }

  #: (String) -> bool
  def self.file?(path) = %x{
    fi, err := os.Stat(string(path))
    return Boolean(err == nil && fi.Mode().IsRegular())
  }

  # The same file (device and inode, symlinks followed), as MRI's; false when either is missing.
  #: (String | Pathname | File, String | Pathname | File) -> bool
  def self.identical?(a, b)
    sa = __identical_stat(a)
    sb = __identical_stat(b)
    return false unless sa && sb

    sa.dev == sb.dev && sa.ino == sb.ino
  end

  #: (String | Pathname | File) -> File::Stat?
  def self.__identical_stat(x)
    return x.stat if x.is_a?(File)

    path = x.to_s
    File.exist?(path) ? File.stat(path) : nil
  end

  #: (String) -> bool
  def self.symlink?(path) = %x{
    fi, err := os.Lstat(string(path))
    return Boolean(err == nil && fi.Mode()&os.ModeSymlink != 0)
  }

  #: (String) -> bool
  def self.directory?(path) = %x{
    fi, err := os.Stat(string(path))
    return Boolean(err == nil && fi.IsDir())
  }

  #: (String) -> bool
  def self.zero?(path) = exist?(path) && size(path) == 0

  #: (String) -> bool
  def self.empty?(path) = zero?(path)

  #: (String) -> bool
  def self.readable?(path) = %x{ Boolean(syscall.Access(string(path), 4) == nil) }

  #: (String) -> bool
  def self.writable?(path) = %x{ Boolean(syscall.Access(string(path), 2) == nil) }

  #: (String) -> bool
  def self.executable?(path) = %x{ Boolean(syscall.Access(string(path), 1) == nil) }

  #: (String) -> bool
  def self.grpowned?(path) = %x{
    fi, err := os.Stat(string(path))
    return Boolean(err == nil && rbStatGroupOwned(fi))
  }

  #: (String) -> bool
  def self.owned?(path) = %x{
    fi, err := os.Stat(string(path))
    if err != nil {
      return false
    }
    st, ok := fi.Sys().(*syscall.Stat_t)
    return Boolean(ok && int(st.Uid) == os.Geteuid())
  }

  #: (String) -> String
  def self.realpath(path) = %x{
    p, err := "", error(syscall.ENOENT)
    if path != "" {
      p, err = filepath.EvalSymlinks(string(path)) // before any Clean: "link/.." is the parent of link's target
    }
    if errors.Is(err, syscall.ENOTDIR) { // MRI takes "file/" and "file/.."
      p, err = filepath.EvalSymlinks(filepath.Clean(string(path)))
    }
    if err != nil {
      panic(rbSysErr(err, "rb_check_realpath_internal", string(path)))
    }
    if !filepath.IsAbs(p) {
      p = filepath.Join(rbGetwd(), p)
    }
    return String(p)
  }

  #: (String, String?) -> String
  def self.__realpath_2(path, dir)
    return realpath(path) if dir.nil? || path.start_with?("/")

    realpath(File.join(dir, path))
  end

  #: (String) -> [String, String]
  def self.split(path) = [dirname(path), basename(path)]

  #: (String) -> String
  def self.ftype(path) = lstat(path).ftype

  #: (String) -> File::Stat
  def self.lstat(path) = %x{
    fi, err := os.Lstat(string(path))
    if err != nil {
      panic(rbSysErr(err, "rb_file_s_lstat", string(path)))
    }
    return &File_Stat{fi: fi}
  }

  #: (String) -> String
  def self.readlink(path) = %x{
    s, err := os.Readlink(string(path))
    if err != nil {
      panic(rbSysErr(err, "rb_readlink", string(path)))
    }
    return String(s)
  }

  #: (Integer, *String) -> Integer
  def self.chmod(mode, *paths) = %x{
    fm := fs.FileMode(mode & 0o777)
    if mode&0o4000 != 0 {
      fm |= fs.ModeSetuid
    }
    if mode&0o2000 != 0 {
      fm |= fs.ModeSetgid
    }
    if mode&0o1000 != 0 {
      fm |= fs.ModeSticky
    }
    for _, p := range rest_ {
      if err := os.Chmod(string(p), fm); err != nil {
        panic(rbSysErr(err, "apply2files", string(p)))
      }
    }
    return Integer(len(rest_))
  }

  # nil leaves the owner or the group as it is (chown(2)'s -1).
  #: (Integer?, Integer?, *String) -> Integer
  def self.chown(owner, group, *paths) = %x{
    uid, gid := -1, -1
    if owner.ok {
      uid = int(owner.v)
    }
    if group.ok {
      gid = int(group.v)
    }
    for _, p := range rest_ {
      if err := os.Chown(string(p), uid, gid); err != nil {
        panic(rbSysErr(err, "apply2files", string(p)))
      }
    }
    return Integer(len(rest_))
  }

  #: (String, String) -> Integer
  def self.symlink(old, dst) = %x{
    if err := os.Symlink(string(old), string(dst)); err != nil {
      panic(rbSysErr(err, "rb_file_s_symlink", "("+string(old)+", "+string(dst)+")"))
    }
    return 0
  }

  #: (String, String) -> Integer
  def self.link(old, dst) = %x{
    if err := os.Link(string(old), string(dst)); err != nil {
      panic(rbSysErr(err, "rb_file_s_link", "("+string(old)+", "+string(dst)+")"))
    }
    return 0
  }

  #: (String, Integer) -> Integer
  def self.truncate(path, n) = %x{
    if err := os.Truncate(string(path), int64(n)); err != nil {
      panic(rbSysErr(err, "rb_file_s_truncate", string(path)))
    }
    return 0
  }

  #: (String) -> Integer
  def self.size(path) = %x{
    fi, err := os.Stat(string(path))
    if err != nil {
      panic(rbSysErr(err, "rb_file_s_size", string(path)))
    }
    return Integer(fi.Size())
  }

  #: (String) -> Integer?
  def self.size?(path) = zero?(path) || !exist?(path) ? nil : size(path)

  #: (String) -> Integer
  def self.delete(path) = %x{
    if err := syscall.Unlink(string(path)); err != nil { // not os.Remove, which falls back to rmdir
      panic(rbSysErr(err, "apply2files", string(path)))
    }
    return 1
  }

  #: (String) -> Integer
  def self.unlink(path) = File.delete(path)

  #: (String, String) -> Integer
  def self.rename(from, to) = %x{
    err := os.Rename(string(from), string(to))
    if err != nil {
      panic(rbSysErr(err, "rb_file_s_rename", "("+string(from)+", "+string(to)+")"))
    }
    return 0
  }

  #: (String, ?String) -> String
  def self.basename(path, suffix = "") = %x{ String(rbBasename(string(path), string(suffix))) }

  #: (String) -> String
  def self.dirname(path) = %x{ String(rbDirname(string(path))) }

  #: (String) -> String
  def self.extname(path) = %x{ String(rbExtname(string(path))) }

  # Arrays (nested too) are flattened into the parts, as MRI does.
  #: (*(String | Array[untyped])) -> String
  def self.join(*parts) = %x{
    if len(rest_) == 2 { // two Strings, the common call: no flattening, one allocation
      a, aok := rbUnbox(rest_[0]).(String)
      b, bok := rbUnbox(rest_[1]).(String)
      if aok && bok && a != "" && b != "" && a[len(a)-1] != '/' && b[0] != '/' && strings.IndexByte(string(a), 0) < 0 && strings.IndexByte(string(b), 0) < 0 {
        return a + "/" + b
      }
    }
    flat := &Array[any]{}
    rbFlattenInto(flat, rest_, -1)
    out := ""
    for i, p := range flat.s {
      str, ok := rbUnbox(p).(String)
      if !ok {
        str, ok = rbPathText(p)
      }
      if !ok {
        panic(NewTypeError(Ref(String("no implicit conversion of " + rbClassName(p) + " into String"))))
      }
      s := string(str)
      if strings.IndexByte(s, 0) >= 0 {
        panic(NewArgumentError(Ref(String("string contains null byte"))))
      }
      switch { // MRI keeps the right part's separators and drops the left's
      case i == 0:
        out = s
      case strings.HasPrefix(s, "/"):
        out = strings.TrimRight(out, "/") + s
      case strings.HasSuffix(out, "/"):
        out += s
      default:
        out += "/" + s
      }
    }
    return String(out)
  }

  #: (String) -> String
  def self.expand_path(path) = %x{ String(rbExpandPath(string(path))) }

  # A relative path against dir (itself expanded, so it may start with ~); nil dir is the working directory.
  #: (String, String?) -> String
  def self.__expand_path_2(path, dir)
    return expand_path(path) unless dir
    return expand_path(path) if path.start_with?("/", "~")

    expand_path(File.join(expand_path(dir), path))
  end

  #: (String | Pathname, String | Pathname, ?Integer) -> bool
  def self.fnmatch(pattern, path, flags = 0) = %x{ Boolean(rbFnmatch(string(rbToS(pattern)), string(rbToS(path)), int(flags))) }

  #: (String | Pathname, String | Pathname, ?Integer) -> bool
  def self.fnmatch?(pattern, path, flags = 0) = fnmatch(pattern, path, flags)

  # expand_path without `~`: a leading ~ is a directory name like any other.
  #: (String, ?String?) -> String
  def self.absolute_path(path, dir = nil)
    return expand_path(path) if path.start_with?("/")

    expand_path(File.join(dir ? absolute_path(dir) : Dir.pwd, path))
  end

  #: (String) -> bool
  def self.absolute_path?(path) = %x{ Boolean(strings.HasPrefix(string(path), "/")) }

  #: () -> String
  def path = %x{ String(self.path) }

  # A reading File without one is default_external's, a writing one has none, as in MRI.
  #: () -> Encoding?
  def external_encoding
    e = __ext
    return Encoding.find(e) unless e.empty?

    __readable? ? Encoding.default_external : nil
  end

  #: () -> Encoding?
  def internal_encoding
    e = __int
    e.empty? ? nil : Encoding.find(e)
  end

  #: (untyped, ?untyped) -> File
  def set_encoding(ext, intern = nil) = %x{
    self.rbFrozenGuard()
    e := rbSetEncoding(ext, intern)
    e.bin, e.raw, e.src, e.unread, e.restart = self.enc.bin, self.enc.raw, self.enc.src, self.enc.unread, self.enc.restart
    same := e.ext == self.enc.ext && e.intern == self.enc.intern // keep the transcoder and what it has read ahead
    self.enc = e
    if self.r != nil && !same {
      self.r = self.enc.readerFor(self.r, self.f)
    }
    self.conv = self.enc.writeConv
    return self
  }

  # Binary from here on: no conversion either way, external encoding ASCII-8BIT.
  #: () -> File
  def binmode = %x{
    self.rbFrozenGuard()
    self.rbOpen()
    self.enc = rbIOEnc{ext: "ASCII-8BIT", bin: true, raw: self.enc.raw, unread: self.enc.unread}
    if self.r != nil {
      self.r = self.enc.readerFor(self.r, self.f)
    }
    self.conv = nil
    return self
  }

  #: () -> bool
  def binmode? = %x{
    self.rbFrozenGuard()
    self.rbOpen()
    return Boolean(self.enc.bin)
  }

  #: () -> String
  def __ext = %x{
    self.rbFrozenGuard()
    return String(self.enc.ext)
  }

  #: () -> String
  def __int = %x{
    self.rbFrozenGuard()
    return String(self.enc.intern)
  }

  #: () -> bool
  def __readable? = %x{
    self.rbFrozenGuard()
    return Boolean(self.r != nil)
  }

  #: (untyped) -> Integer
  def write(x) = %x{
    self.rbFrozenGuard()
    self.rbOpen()
    s := string(rbToS(x))
    if s == "" { // MRI checks writability only when there is something to write
      return 0
    }
    if self.w == nil {
      panic(NewIOError(Ref[String]("not opened for writing")))
    }
    self.rbUnread()
    if self.conv != nil {
      s = self.conv(s)
    }
    _, _ = self.w.WriteString(s)
    if self.sync {
      _ = self.w.Flush()
    }
    return Integer(len(s))
  }

  # pread(length, offset): length bytes at offset, the position left alone; EOFError at or past the end.
  # @binary
  #: (Integer, Integer) -> String
  def pread(length, offset) = %x{
    self.rbFrozenGuard()
    self.rbReadable()
    if length < 0 {
      panic(NewArgumentError(Ref[String]("negative string size (or size too big)")))
    }
    if length == 0 {
      return ""
    }
    if offset < 0 {
      panic(rbSysErr(syscall.EINVAL, "pread", self.path))
    }
    buf := make([]byte, length)
    n, err := self.f.ReadAt(buf, int64(offset))
    if n == 0 {
      if err != nil && !errors.Is(err, io.EOF) {
        panic(rbSysErr(err, "pread", self.path))
      }
      panic(NewEOFError(Ref[String]("end of file reached")))
    }
    return String(buf[:n])
  }

  # pwrite(data, offset): data's bytes at offset, the position left alone; the count written.
  #: (untyped, Integer) -> Integer
  def pwrite(data, offset) = %x{
    self.rbFrozenGuard()
    self.rbOpen()
    if self.w == nil {
      panic(NewIOError(Ref[String]("not opened for writing")))
    }
    self.rbUnread()
    _ = self.w.Flush()
    s := string(rbToS(data))
    n, err := self.f.WriteAt([]byte(s), int64(offset))
    if err != nil {
      panic(rbSysErr(err, "pwrite", self.path))
    }
    return Integer(n)
  }

  # sysread(length): at most length bytes straight from the file; EOFError at the end. MRI's IOError after a
  # buffered read (readline) is not raised: rugaroo's reads buffer where MRI's read(n) does not.
  # @binary
  #: (Integer) -> String
  def sysread(length) = %x{
    self.rbFrozenGuard()
    self.rbReadable()
    if length < 0 {
      panic(NewArgumentError(Ref(String(fmt.Sprintf("negative length %d given", length)))))
    }
    if length == 0 {
      return ""
    }
    buf := make([]byte, length)
    if k := self.r.Buffered(); k > 0 { // MRI's read(n) leaves nothing buffered, rugaroo's may: those bytes come first
      n, _ := self.r.Read(buf[:min(int(length), k)])
      return String(buf[:n])
    }
    n, err := self.f.Read(buf)
    if n == 0 {
      if err != nil && !errors.Is(err, io.EOF) {
        panic(rbSysErr(err, "sysread", self.path))
      }
      panic(NewEOFError(Ref[String]("end of file reached")))
    }
    return String(buf[:n])
  }

  # syswrite(data): data's bytes straight to the file, after what write buffered; the count written.
  #: (untyped) -> Integer
  def syswrite(data) = %x{
    self.rbFrozenGuard()
    self.rbOpen()
    if self.w == nil {
      panic(NewIOError(Ref[String]("not opened for writing")))
    }
    self.rbUnread()
    _ = self.w.Flush()
    n, err := self.f.WriteString(string(rbToS(data)))
    if err != nil {
      panic(rbSysErr(err, "syswrite", self.path))
    }
    return Integer(n)
  }

  # write_nonblock(data): a regular file never blocks, so syswrite's write.
  #: (untyped) -> Integer
  def write_nonblock(data) = syswrite(data)

  #: () -> bool
  def sync = %x{
    self.rbFrozenGuard()
    self.rbOpen()
    return Boolean(self.sync)
  }

  #: (bool) -> bool
  def sync=(on)
    %x{
    self.rbFrozenGuard()
    self.rbOpen()
    self.sync = bool(on)
    if self.sync && self.w != nil {
      _ = self.w.Flush()
    }
    return on
    }
  end

  #: (untyped) -> File
  def <<(x)
    write(x)
    self
  end

  #: (?untyped, ?untyped, ?chomp: bool) -> String
  def readline(a = $/, b = nil, chomp: false)
    line = __gets_any(a, b, chomp, "readline")
    raise EOFError, "end of file reached" unless line

    line
  end

  #: () -> String?
  def gets = %x{
    self.rbFrozenGuard()
    self.rbReadable()
    line, err := self.r.ReadString('\\n')
    if line == "" && err != nil {
      return nil
    }
    self.lineno++
    rbNoteLineNo(self.lineno)
    s := String(line)
    return &s
  }

  # The count of lines gets has read (each_line and readline too); rewind sets it back to 0.
  #: () -> Integer
  def lineno = %x{
    self.rbFrozenGuard()
    self.rbReadable()
    return Integer(self.lineno)
  }

  #: (Integer) -> Integer
  def lineno=(n)
    %x{
    self.rbFrozenGuard()
    self.rbReadable()
    self.lineno = rbCInt(n)
    return n
    }
  end

  #: () -> String
  def read = %x{
    self.rbFrozenGuard()
    self.rbReadable()
    return rbReadRest(self.r, self.f)
  }

  # read(length): at most length bytes, nil at the end (but "" for 0); nil length reads the rest
  # @binary
  #: (Integer?) -> String?
  def __read_1(length) = %x{
    self.rbFrozenGuard()
    self.rbReadable()
    if !length.ok {
      s := rbReadRest(self.r, self.f)
      return &s
    }
    if length.v < 0 {
      panic(NewArgumentError(Ref(String(fmt.Sprintf("negative length %d given", length.v)))))
    }
    if length.v == 0 {
      s := String("")
      return &s
    }
    buf := make([]byte, length.v)
    n, _ := io.ReadFull(self.r, buf)
    if n == 0 {
      return nil
    }
    s := String(buf[:n])
    return &s
  }

  # gets(sep), gets(limit), gets(sep, limit) (decision 181): "" is paragraph mode, nil the rest of the file
  #: (String | Integer | nil) -> String?
  def __gets_1(arg) = %x{
    self.rbFrozenGuard()
    self.rbReadable()
    switch v := rbUnbox(arg).(type) {
    case Integer:
      return rbGetsFrom(self.r, Ref(String("\\n")), int(v), &self.lineno)
    case String:
      return rbGetsFrom(self.r, &v, -1, &self.lineno)
    }
    return rbGetsFrom(self.r, nil, -1, &self.lineno)
  }

  # foreach's line: sep/limit as gets takes them, given untyped; chomp drops the separator
  #: (untyped, untyped, bool, ?String) -> String?
  def __gets_any(a, b, chomp, name = "foreach") = %x{
    self.rbFrozenGuard()
    self.rbReadable()
    sep, limit := Ref(String("\\n")), -1
    if n, ok := rbUnbox(a).(Integer); ok && b == nil {
      limit = int(n)
    } else {
      switch x := rbUnbox(a).(type) {
      case nil:
        sep = nil
      case String:
        sep = &x
      default:
        c, ok := rbImplicitConv[String](x)
        if !ok {
          panic(rbConvError(x, "String"))
        }
        sep = &c
      }
      switch x := rbUnbox(b).(type) {
      case nil:
      case Integer:
        limit = int(x)
      default:
        c, ok := rbImplicitConv[Integer](x)
        if !ok {
          panic(rbConvError(x, "Integer"))
        }
        limit = int(c)
      }
    }
    if limit == 0 {
      panic(NewArgumentError(Ref(String("invalid limit: 0 for " + string(name)))))
    }
    line := rbGetsFrom(self.r, sep, limit, &self.lineno)
    if line == nil || !bool(chomp) || sep == nil {
      return line
    }
    t := string(*line)
    switch *sep {
    case "\\n":
      if strings.HasSuffix(t, "\\n") {
        t = strings.TrimSuffix(strings.TrimSuffix(t, "\\n"), "\\r")
      }
    case "":
      t = strings.TrimRight(t, "\\n")
    default:
      t = strings.TrimSuffix(t, string(*sep))
    }
    return Ref(String(t))
  }

  #: (String?, Integer) -> String?
  def __gets_2(sep, limit) = %x{
    self.rbFrozenGuard()
    self.rbReadable()
    return rbGetsFrom(self.r, sep, int(limit), &self.lineno)
  }

  #: () -> Integer
  def fileno = %x{
    if self.f == nil {
      panic(NewIOError(Ref[String]("closed stream")))
    }
    return Integer(self.f.Fd())
  }

  #: () -> File::Stat
  def stat = %x{
    self.rbFrozenGuard()
    if self.f == nil {
      panic(NewIOError(Ref[String]("closed stream")))
    }
    fi, err := self.f.Stat()
    if err != nil {
      panic(rbSysErr(err, "rb_io_stat", self.path))
    }
    return &File_Stat{fi: fi}
  }

  #: () -> bool
  def eof? = %x{
    self.rbFrozenGuard()
    self.rbReadable()
    _, err := self.r.Peek(1)
    return Boolean(err != nil)
  }

  #: () -> String?
  def getc = %x{
    self.rbFrozenGuard()
    self.rbReadable()
    return rbGetc(self.r, self.enc.chars())
  }

  #: () -> Integer?
  def getbyte = %x{
    self.rbFrozenGuard()
    self.rbReadable()
    return rbOptFromPtr(rbGetbyte(self.r))
  }

  #: () -> String
  def readchar = %x{
    self.rbFrozenGuard()
    self.rbReadable()
    return *rbEOF(rbGetc(self.r, self.enc.chars()))
  }

  #: () -> Integer
  def readbyte = %x{
    self.rbFrozenGuard()
    self.rbReadable()
    return *rbEOF(rbGetbyte(self.r))
  }

  #: (String) -> nil
  def ungetc(s) = %x{
    self.rbFrozenGuard()
    self.rbReadable()
    self.rbUngetc(string(s))
  }

  # An Integer is a codepoint of the read encoding, as MRI's rb_enc_uint_chr: UTF-8, or else a byte.
  #: (Integer) -> nil
  def __ungetc_integer(c) = ungetc(__utf8? ? c.chr(Encoding::UTF_8) : c.chr)

  #: () -> bool
  def __utf8? = %x{ Boolean(self.enc.utf()) }

  #: () { (String) -> void } -> void
  def each_char
    while (c = getc)
      yield c
    end
  end

  #: () { (Integer) -> void } -> void
  def each_byte
    while (b = getbyte)
      yield b
    end
  end

  #: () -> Integer
  def pos = %x{
    self.rbFrozenGuard()
    self.rbOpen()
    if self.w != nil {
      _ = self.w.Flush()
    }
    self.rbUnread()
    off, err := self.f.Seek(0, io.SeekCurrent)
    if err != nil {
      panic(rbSysErr(err, "rb_io_tell", self.path))
    }
    if self.r != nil {
      off -= int64(self.rbAheadLen()) // 0 unless the file cannot seek
    }
    return Integer(off)
  }

  #: () -> Integer
  def tell = pos

  # fcntl(2) with an integer argument (Fcntl::F_SETFD, Fcntl::FD_CLOEXEC); its result, as MRI's.
  #: (Integer, ?Integer) -> Integer
  def fcntl(cmd, arg = 0) = %x{
    self.rbFrozenGuard()
    if self.f == nil {
      panic(NewIOError(Ref[String]("closed stream")))
    }
    r, _, errno := syscall.Syscall(syscall.SYS_FCNTL, self.f.Fd(), uintptr(cmd), uintptr(arg))
    if errno != 0 {
      panic(rbSysErr(errno, "rb_io_fcntl", self.path))
    }
    return Integer(r)
  }

  # LOCK_SH, LOCK_EX or LOCK_UN, with LOCK_NB not to wait: 0, or false when LOCK_NB finds it held.
  #: (Integer) -> untyped
  def flock(op) = %x{
    self.rbFrozenGuard()
    if self.w != nil {
      _ = self.w.Flush()
    }
    if err := syscall.Flock(int(self.f.Fd()), int(op)); err != nil {
      if errors.Is(err, syscall.EWOULDBLOCK) {
        return Boolean(false)
      }
      panic(rbSysErr(err, "rb_file_flock", self.path))
    }
    return Integer(0)
  }

  #: (Integer, ?Integer) -> Integer
  def seek(offset, whence = 0) = %x{
    self.rbFrozenGuard()
    self.rbOpen()
    if self.w != nil {
      _ = self.w.Flush()
    }
    if whence == 1 && self.r != nil {
      offset -= Integer(self.rbAheadLen())
    }
    if err := self.rbSeekTo(int64(offset), int(whence)); err != nil {
      panic(rbSysErr(err, "rb_io_seek", self.path))
    }
    return 0
  }

  #: () -> Integer
  def rewind
    self.lineno = 0
    seek(0)
  end

  #: (Integer) -> Integer
  def pos=(offset)
    seek(offset)
    offset
  end

  #: () -> File
  def flush = %x{
    self.rbFrozenGuard()
    self.rbOpen()
    if self.w != nil {
      _ = self.w.Flush()
      self.rbUnread()
    }
    return self
  }

  #: () -> self
  def dup = %x{
    self.rbFrozenGuard()
    self.rbOpen()
    return self
  }

  # What Kernel#clone copies with.
  #: () -> untyped
  def _dup = dup

  #: () -> nil
  def close = %x{
    if self.f == nil {
      return
    }
    if self.w != nil {
      _ = self.w.Flush()
    }
    _ = self.f.Close()
    self.f = nil
  }

  #: () -> bool
  def closed? = %x{ Boolean(self.f == nil) }

  #: (String | File, ?String?) -> self
  def reopen(other, mode = nil) # MRI's rb_io_reopen: a path keeps the original flags unless given a mode; a File lends a dup of its descriptor
    return __reopen_file(other) if other.is_a?(File)

    __take(mode ? File.new(other, mode) : File.__new_flags(other, __reopen_flags, 0o666))
  end

  #: () -> Integer
  def __reopen_flags = %x{
    self.rbFrozenGuard()
    return Integer(self.oflag &^ syscall.O_EXCL)
  }

  #: (File) -> self
  def __take(nf) = %x{
    if self.f != nil {
      if self.w != nil {
        _ = self.w.Flush()
      }
      _ = self.f.Close()
    }
    lineno := self.lineno
    *self = *nf
    self.lineno = lineno
    return self
  }

  #: (File) -> self
  def __reopen_file(o) = %x{
    self.rbFrozenGuard()
    if self.f == nil || o.f == nil {
      panic(NewIOError(Ref[String]("closed stream")))
    }
    if self.w != nil {
      _ = self.w.Flush()
    }
    if o.w != nil {
      _ = o.w.Flush()
    }
    pos := int64(o.Pos())
    fd, err := syscall.Dup(int(o.f.Fd()))
    if err != nil {
      panic(rbSysErr(err, "dup", o.path))
    }
    _ = self.f.Close()
    nf := os.NewFile(uintptr(fd), o.path)
    self.f, self.path, self.oflag, self.enc, self.conv, self.lineno = nf, o.path, o.oflag, o.enc, o.conv, o.lineno
    self.r, self.w = nil, nil
    if o.r != nil {
      self.r = bufio.NewReader(nf)
      o.r.Reset(o.f) // the shared offset moves to pos below, so o's read-ahead is stale
    }
    if o.w != nil {
      self.w = bufio.NewWriter(nf)
    }
    if _, err := nf.Seek(pos, io.SeekStart); err != nil {
      panic(rbSysErr(err, "lseek", o.path))
    }
    return self
  }

  #: () -> String
  def inspect = %x{
    s := "#<File:" + self.path
    if self.f == nil {
      s += " (closed)"
    }
    return String(s + ">")
  }
end

# File.stat's result: a snapshot of os.Stat.
# @go_type struct { fi os.FileInfo }
class File::Stat < Object
  #: () -> Integer
  def size = %x{ Integer(self.fi.Size()) }

  #: () -> Time
  def mtime = %x{ &Time{t: self.fi.ModTime()} }

  #: () -> Time
  def atime = %x{ &Time{t: rbAtime(self.fi)} }

  #: () -> Time
  def ctime = %x{ &Time{t: rbCtime(self.fi)} }

  # The mode bits as the effective user sees them (root: any), as MRI's Stat#writable? and friends.
  #: () -> bool
  def writable? = %x{ Boolean(rbStatAccess(self.fi, 2)) }

  #: () -> bool
  def readable? = %x{ Boolean(rbStatAccess(self.fi, 4)) }

  #: () -> bool
  def executable? = %x{ Boolean(rbStatAccess(self.fi, 1)) }

  #: () -> Integer
  def uid = %x{
    if st, ok := self.fi.Sys().(*syscall.Stat_t); ok {
      return Integer(st.Uid)
    }
    return 0
  }

  #: () -> Integer
  def gid = %x{
    if st, ok := self.fi.Sys().(*syscall.Stat_t); ok {
      return Integer(st.Gid)
    }
    return 0
  }

  #: () -> bool
  def grpowned? = %x{ Boolean(rbStatGroupOwned(self.fi)) }

  #: () -> bool
  def file? = %x{ Boolean(self.fi.Mode().IsRegular()) }

  #: () -> bool
  def directory? = %x{ Boolean(self.fi.IsDir()) }

  #: () -> bool
  def zero? = size == 0

  #: () -> bool
  def symlink? = %x{ Boolean(self.fi.Mode()&fs.ModeSymlink != 0) }

  #: () -> String
  def ftype = %x{
    m := self.fi.Mode()
    switch {
    case m.IsRegular():
      return "file"
    case m.IsDir():
      return "directory"
    case m&fs.ModeSymlink != 0:
      return "link"
    case m&fs.ModeCharDevice != 0:
      return "characterSpecial"
    case m&fs.ModeDevice != 0:
      return "blockSpecial"
    case m&fs.ModeNamedPipe != 0:
      return "fifo"
    case m&fs.ModeSocket != 0:
      return "socket"
    }
    return "unknown"
  }

  # Homebrew's LockFile compares these to see that the file it locked is still the one on disk.
  #: () -> Integer
  def ino = %x{
    if st, ok := self.fi.Sys().(*syscall.Stat_t); ok {
      return Integer(st.Ino)
    }
    return 0
  }

  #: () -> Integer
  def dev = %x{
    if st, ok := self.fi.Sys().(*syscall.Stat_t); ok {
      return Integer(st.Dev)
    }
    return 0
  }

  # st_mode, file type bits included (0100644 for a plain file), as MRI's.
  #: () -> Integer
  def mode = %x{
    if st, ok := self.fi.Sys().(*syscall.Stat_t); ok {
      return Integer(st.Mode)
    }
    return Integer(self.fi.Mode().Perm())
  }

  #: (String) -> File::Stat
  def self.new(path) = File.stat(path)

  # MRI's Comparable on mtime; only <=> and == are written out, so the struct keeps no Comparable dispatch
  #: (File::Stat) -> Integer
  def <=>(other) = mtime <=> other.mtime

  #: () -> Integer
  def nlink = %x{
    if st, ok := self.fi.Sys().(*syscall.Stat_t); ok {
      return Integer(st.Nlink)
    }
    return 1
  }

  #: () -> Integer
  def blocks = %x{
    if st, ok := self.fi.Sys().(*syscall.Stat_t); ok {
      return Integer(st.Blocks)
    }
    return 0
  }

  #: () -> Integer
  def blksize = %x{
    if st, ok := self.fi.Sys().(*syscall.Stat_t); ok {
      return Integer(st.Blksize)
    }
    return 0
  }

  #: () -> Integer
  def rdev = %x{
    if st, ok := self.fi.Sys().(*syscall.Stat_t); ok {
      return Integer(uint64(st.Rdev))
    }
    return 0
  }

  #: () -> Integer
  def dev_major = File::Stat.__major(dev)

  #: () -> Integer
  def dev_minor = File::Stat.__minor(dev)

  #: () -> Integer
  def rdev_major = File::Stat.__major(rdev)

  #: () -> Integer
  def rdev_minor = File::Stat.__minor(rdev)

  #: (Integer) -> Integer
  def self.__major(d) = %x{ rbDevMajor(uint64(d)) }

  #: (Integer) -> Integer
  def self.__minor(d) = %x{ rbDevMinor(uint64(d)) }

  #: () -> Integer?
  def size? = size.zero? ? nil : size

  #: () -> Integer?
  def world_readable? = mode & 0o004 == 0 ? nil : mode & 0o777

  #: () -> Integer?
  def world_writable? = mode & 0o002 == 0 ? nil : mode & 0o777

  #: () -> bool
  def setuid? = mode & 0o4000 != 0

  #: () -> bool
  def setgid? = mode & 0o2000 != 0

  #: () -> bool
  def sticky? = mode & 0o1000 != 0

  #: () -> bool
  def pipe? = ftype == "fifo"

  #: () -> bool
  def socket? = ftype == "socket"

  #: () -> bool
  def blockdev? = ftype == "blockSpecial"

  #: () -> bool
  def chardev? = ftype == "characterSpecial"

  #: () -> bool
  def owned? = uid == Process.euid

  # ponytail: the real-uid checks use the effective ids, which differ only under setuid; check real ids if a setuid program needs them
  #: () -> bool
  def readable_real? = readable?

  #: () -> bool
  def writable_real? = writable?

  #: () -> bool
  def executable_real? = executable?
end

# FileTest: File's predicates as module functions.
module FileTest
  #: (String) -> bool
  def self.exist?(path) = File.exist?(path)

  #: (String) -> bool
  def self.file?(path) = File.file?(path)

  #: (String) -> bool
  def self.directory?(path) = File.directory?(path)

  #: (String) -> bool
  def self.symlink?(path) = File.symlink?(path)

  #: (String) -> bool
  def self.zero?(path) = File.zero?(path)

  #: (String) -> bool
  def self.empty?(path) = File.empty?(path)

  #: (String) -> Integer
  def self.size(path) = File.size(path)

  #: (String) -> Integer?
  def self.size?(path) = File.size?(path)

  #: (String) -> bool
  def self.readable?(path) = File.readable?(path)

  #: (String) -> bool
  def self.writable?(path) = File.writable?(path)

  #: (String) -> bool
  def self.executable?(path) = File.executable?(path)

  #: (String) -> bool
  def self.owned?(path) = File.owned?(path)
end

class Dir < Object
  attr_reader :path #: String

  #: (String) -> void
  def initialize(path)
    raise Errno::ENOTDIR, "Not a directory @ dir_initialize - #{path}" if File.exist?(path) && !File.directory?(path)

    Dir.children(path) # ENOENT, as MRI's dir_initialize
    @path = path
  end

  #: [T] (String) { (Dir) -> T } -> T
  def self.open(path)
    d = Dir.new(path)
    yield d
  end

  #: (String) -> Dir
  def self.__open_enum(path) = Dir.new(path)

  # ponytail: sorted, as Dir.children; MRI walks readdir order.
  #: () { (String) -> void } -> void
  def each
    __frozen_guard
    Dir.entries(path).each { |e| yield e }
  end

  #: () -> Array[String]
  def children
    __frozen_guard
    Dir.children(path)
  end

  #: () -> Array[String]
  def entries = Dir.entries(path)

  #: () { (String) -> void } -> void
  def each_child
    __frozen_guard
    Dir.children(path).each { |e| yield e }
  end

  #: () -> String
  def to_path = path

  #: () -> nil
  def close
    __frozen_guard
    nil
  end

  #: () -> String
  def inspect = "#<Dir:#{path}>"

  # Dir.home(user): that user's home, from the user database; MRI's ArgumentError for one it does not know.
  #: (String?) -> String
  def self.__home_1(name) = %x{
    if name == nil {
      if h, ok := os.LookupEnv("HOME"); ok {
        return String(h)
      }
      return String(rbHome(""))
    }
    u, err := user.Lookup(string(*name))
    if err != nil {
      panic(NewArgumentError(Ref(String("user " + string(*name) + " doesn't exist"))))
    }
    return String(u.HomeDir)
  }

  #: () -> String
  def self.home = %x{
    if h, ok := os.LookupEnv("HOME"); ok {
      return String(h)
    }
    return String(rbHome(""))
  }

  #: () -> String
  def self.getwd = pwd

  #: (String) -> bool
  def self.empty?(path) = %x{
    es, err := os.ReadDir(string(path))
    if errors.Is(err, fs.ErrNotExist) {
      panic(rbSysErr(err, "rb_dir_s_empty_p", string(path)))
    }
    return Boolean(err == nil && len(es) == 0)
  }

  #: (String) -> Integer
  def self.delete(path) = rmdir(path)

  #: (String) -> Integer
  def self.unlink(path) = rmdir(path)

  #: () -> String
  def self.pwd = %x{
    return String(rbGetwd())
  }

  # ponytail: sorted, where MRI's children/entries come in readdir order; sort both sides to compare.
  #: (String) -> Array[String]
  def self.children(path) = %x{
    es, err := os.ReadDir(string(path))
    if err != nil {
      panic(rbSysErr(err, "dir_initialize", string(path)))
    }
    names := make([]string, len(es))
    for i, e := range es {
      names[i] = e.Name()
    }
    return rbStrs(names)
  }

  #: (String) -> Array[String]
  def self.entries(path) = [".", ".."] + children(path)

  # `*`, `?`, `[set]`, `**/`, `{a,b}` and a trailing `/`, in MRI's sorted order (rbGlob, decision 94); flags may be
  # File::FNM_DOTMATCH.
  # `base:` is the directory relative patterns match in; results carry no base prefix, an absolute pattern ignores it.
  #: (String, ?Integer, ?base: String?) -> Array[String]
  def self.glob(pattern, flags = 0, base: nil) = %x{
    dir := ""
    if base != nil {
      dir = string(*base)
    }
    return rbStrs(rbGlob(string(pattern), dir, int(flags)))
  }

  # Several patterns: each one's matches, in order (rubocop's TargetFinder#find_files; decision 444).
  #: (Array[String], ?Integer, ?base: String?) -> Array[String]
  def self.__glob_array(patterns, flags = 0, base: nil)
    out = [] #: Array[String]
    patterns.each { |pattern| out.concat(glob(pattern, flags, base: base)) }
    out
  end

  #: (*String, ?base: String?) -> Array[String]
  def self.[](*patterns, base: nil)
    out = [] #: Array[String]
    patterns.each { |pat| out.concat(glob(pat, base: base)) }
    out
  end

  # ponytail: sorted, like children.
  #: (String) { (String) -> void } -> nil
  def self.each_child(path)
    children(path).each { |c| yield c }
  end

  #: (String) { (String) -> void } -> nil
  def self.foreach(path)
    entries(path).each { |c| yield c }
  end

  #: (String) -> Enumerator[String]
  def self.__foreach_enum(path) = entries(path).each

  #: (String) -> Enumerator[String]
  def self.__each_child_enum(path) = children(path).each

  # The working directory is the process's: other threads see the change too, as in MRI.
  #: [T] (String) { (String) -> T } -> T
  def self.chdir(path)
    old = pwd
    __chdir(path, "dir_chdir0")
    begin
      yield path
    ensure
      __chdir(old, "dir_chdir0")
    end
  end

  # Blockless Dir.chdir (decision 12's `__<name>_enum` stands for "no block").
  #: (String) -> Integer
  def self.__chdir_enum(path)
    __chdir(path, "chdir_path")
    0
  end

  #: (String, String) -> void
  def self.__chdir(path, where) = %x{
    if err := os.Chdir(string(path)); err != nil {
      panic(rbSysErr(err, string(where), string(path)))
    }
  }

  #: (String) -> bool
  def self.exist?(path) = File.directory?(path)

  # mode nil is 0777; the umask applies, as MRI's.
  #: (String, ?Integer?) -> Integer
  def self.mkdir(path, mode = nil) = %x{
    fm := fs.FileMode(0o777)
    if mode.ok {
      fm = fs.FileMode(mode.v & 0o777)
      if mode.v&0o4000 != 0 {
        fm |= fs.ModeSetuid
      }
      if mode.v&0o2000 != 0 {
        fm |= fs.ModeSetgid
      }
      if mode.v&0o1000 != 0 {
        fm |= fs.ModeSticky
      }
    }
    err := os.Mkdir(string(path), fm) //nolint:gosec // MRI's mode; the umask applies
    if err != nil {
      panic(rbSysErr(err, "dir_s_mkdir", string(path)))
    }
    return 0
  }

  #: (String) -> Integer
  def self.rmdir(path) = %x{
    err := syscall.Rmdir(string(path)) // os.Remove would unlink a file too
    if err != nil {
      panic(rbSysErr(err, "dir_s_rmdir", string(path)))
    }
    return 0
  }
end
