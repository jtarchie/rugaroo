# rbs_inline: enabled

require_relative "fileutils"
require_relative "etc"

# `require "tmpdir"`: Dir.mktmpdir. MRI's tmpdir.rb loads fileutils and etc.
class Dir
  # The directory and its contents go when the block returns. prefix_suffix is a prefix String or a [prefix, suffix]
  # pair; tmpdir is where it goes (Dir.tmpdir by default): a String or a Pathname.
  #: [T] (?untyped, ?untyped) { (String) -> T } -> T
  def self.mktmpdir(prefix_suffix = nil, tmpdir = nil)
    dir = __mktmp(prefix_suffix, tmpdir || Dir.tmpdir)
    begin
      yield dir
    ensure
      __rm_rf(dir)
    end
  end

  # Without a block: the new directory's path, left for the caller to remove.
  #: () -> String
  def self.__mktmpdir_0 = __mktmp(nil, Dir.tmpdir)

  #: (untyped) -> String
  def self.__mktmpdir_1(prefix_suffix) = __mktmp(prefix_suffix, Dir.tmpdir)

  #: (untyped, untyped) -> String
  def self.__mktmpdir_2(prefix_suffix, tmpdir) = __mktmp(prefix_suffix, tmpdir || Dir.tmpdir)

  #: (untyped, untyped) -> String
  def self.__mktmp(prefix_suffix, tmpdir) = %x{
    prefix, suffix := "d", ""
    switch v := rbUnbox(prefix_suffix).(type) {
    case String:
      prefix = string(v)
    case Array_Any:
      if a := v._ToAny().s; len(a) > 0 {
        prefix = string(rbToS(a[0]))
        if len(a) > 1 {
          suffix = string(rbToS(a[1]))
        }
      }
    }
    dir := ""
    if t := rbUnbox(tmpdir); t != nil {
      dir = string(rbToS(t))
    }
    d, err := os.MkdirTemp(dir, prefix+"*"+suffix)
    if err != nil {
      // MRI names the directory it tried (tmpdir/prefix + a random tail), not the system temp dir
      panic(rbSysErr(err, "dir_s_mkdir", filepath.Join(dir, prefix+suffix)))
    }
    return String(d)
  }

  # TMPDIR, TMP, TEMP, then the system's (/tmp: MRI's Etc.systmpdir on Linux; not os.TempDir, which would repeat a
  # rejected TMPDIR), /tmp, `.`: the first writable directory, as MRI (a candidate that is not a directory, not
  # writable or world-writable without the sticky bit is skipped with a warning).
  #: () -> String
  def self.tmpdir = %x{
    for _, c := range [][2]string{{"TMPDIR", os.Getenv("TMPDIR")}, {"TMP", os.Getenv("TMP")}, {"TEMP", os.Getenv("TEMP")},
      {"system temporary path", "/tmp"}, {"/tmp", "/tmp"}, {".", "."}} {
      name, dir := c[0], c[1]
      if dir == "" {
        continue
      }
      dir = rbExpandPath(dir)
      fi, err := os.Stat(dir) //nolint:gosec // the environment's temp dir, read as MRI reads it
      if err != nil {
        continue
      }
      warn := func(why string) { rbStderrIO().Write(String(name + " is " + why + ": " + dir + "\\n")) }
      if !fi.IsDir() {
        warn("not a directory")
        continue
      }
      if syscall.Access(dir, 2) != nil {
        warn("not writable")
        continue
      }
      if fi.Mode().Perm()&0o002 != 0 && fi.Mode()&os.ModeSticky == 0 {
        warn("world-writable")
        continue
      }
      return String(dir)
    }
    panic(NewArgumentError(Ref(String("could not find a temporary directory"))))
  }

  #: (String) -> nil
  def self.__rm_rf(path) = %x{ _ = os.RemoveAll(string(path)) }
end
