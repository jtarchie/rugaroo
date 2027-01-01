# rbs_inline: enabled

require "minitest/autorun"
require "pathname"
require "tempfile"
require "tmpdir"

module FileTests
  # A File read and written through one handle: MRI goes back to where Ruby has read to before it writes.
  class ReadWriteTest < Minitest::Test
    #: (String, ?String) { (File) -> Array[untyped] } -> Array[untyped]
    def edit(mode, content = "line one\nline two\nline three\n")
      Dir.mktmpdir do |dir|
        path = File.join(dir, "f")
        File.binwrite(path, content)
        got = File.open(path, mode) { |io| yield io }
        got + [File.binread(path)]
      end
    end

    def test_read_then_write
      got = edit("r+") do |io|
        a = io.read(4)
        io.write("AB")
        b = io.pos
        c = io.read(3)
        io.write("CD")
        [a, b, c, io.pos]
      end
      assert_equal ["line", 6, "ne\n", 11, "lineABne\nCDne two\nline three\n"], got
    end

    def test_gets_getc_each_line_then_write
      got = edit("r+") do |io|
        a = io.gets
        io.write("AB")
        b = io.gets
        io << "X"
        io.puts "Q"
        [a, b, io.gets, io.lineno]
      end
      assert_equal ["line one\n", "ne two\n", "e three\n", 3, "line one\nABne two\nXQ\ne three\n"], got

      got = edit("r+") do |io|
        a = io.getc
        io.putc "Z"
        b = io.getbyte
        io.print "--"
        [a, b, io.readchar]
      end
      assert_equal ["l", 110, "o", "lZn--one\nline two\nline three\n"], got

      got = edit("r+") do |io|
        lines = [] #: Array[untyped]
        io.each_line do |l|
          io.write("##") if l.include?("two")
          lines << l
        end
        lines
      end
      assert_equal ["line one\n", "line two\n", "ne three\n", "line one\nline two\n##ne three\n"], got

      got = edit("r+") do |io|
        a = io.gets("e")
        io.write("1")
        b = io.gets(3)
        io.write("2")
        c = io.readline
        io.write("3")
        [a, b, c, *io.readlines]
      end
      assert_equal ["line", "one", "line two\n", "ine three\n", "line1one2line two\n3ine three\n"], got
    end

    def test_seek_and_ungetc_then_write
      got = edit("r+") do |io|
        io.gets
        io.seek(2, IO::SEEK_CUR)
        io.write("S")
        io.seek(-3, IO::SEEK_END)
        a = io.read(1)
        io.write("E")
        [a]
      end
      assert_equal ["e", "line one\nliSe two\nline threE\n"], got

      got = edit("r+") do |io|
        io.read(3)
        io.ungetc("e")
        io.write("W")
        [io.pos, io.gets]
      end
      assert_equal [3, "e one\n", "liWe one\nline two\nline three\n"], got

      # asking for the position drops what ungetc pushed back
      got = edit("r+") do |io|
        a = io.gets
        io.ungetc("AB")
        [a, io.pos, io.gets]
      end
      assert_equal ["line one\n", 7, "e\n", "line one\nline two\nline three\n"], got
    end

    def test_write_then_read
      got = edit("r+") do |io|
        io.write("ABC")
        a = io.gets
        io.write("DEF")
        [a, io.read(2), io.pos]
      end
      assert_equal ["e one\n", "e ", 14, "ABCe one\nDEFe two\nline three\n"], got

      got = edit("r+") do |io|
        a = io.eof?
        io.write("START")
        b = [io.eof?, io.read, io.eof?]
        io.write("END")
        [a, *b]
      end
      assert_equal [false, false, "one\nline two\nline three\n", true, "STARTone\nline two\nline three\nEND"], got

      got = edit("w+") do |io|
        io.write("hello world")
        a = io.read
        io.rewind
        b = io.read(5)
        io.write("!!")
        [a, b, io.read]
      end
      assert_equal ["", "hello", "orld", "hello!!orld"], got
    end

    def test_append
      got = edit("a+") do |io|
        a = io.read(4)
        io.write("APP")
        b = [io.pos, io.read]
        io.rewind
        c = io.gets
        io.write("T")
        [a, *b, c, io.pos]
      end
      assert_equal ["line", 32, "", "line one\n", 33, "line one\nline two\nline three\nAPPT"], got
    end

    def test_more_than_a_buffer
      got = edit("r+", "0123456789" * 2000) do |io|
        io.read(8190)
        io.write("ABCDEFGH" * 3)
        a = io.read(4)
        io.write("x" * 9000)
        [a, io.read(3)]
      end
      out = got.pop.to_s
      assert_equal ["4567", "890", 20_000, "89ABCDEFGHABCDEFGHABCDEFGH4567xx"], got + [out.size, out[8188, 32]]
    end

    def test_syswrite_and_pwrite
      got = edit("r+") do |io|
        io.gets
        io.syswrite("K")
        a = io.gets
        io.pwrite("zz", 1)
        [a, io.gets].map(&:to_s)
      end
      assert_equal ["ine two\n", "line three\n", "lzze one\nKine two\nline three\n"], got
    end

    def test_with_an_encoding
      got = edit("r+:iso-8859-1:utf-8", "caf\xE9 un\nd\xE9j\xE0 deux\ntrois\n".b) do |io|
        a = [io.gets, io.pos]
        io.write("é")
        b = io.gets
        io.ungetc("é")
        c = [io.getc, io.gets]
        io.write("é")
        [*a, b, *c]
      end
      assert_equal ["café un\n", 8, "éjà deux\n", "é", "trois\n", "caf\xE9 un\n\xE9\xE9j\xE0 deux\ntrois\n\xE9".b], got
    end

    def test_closed_or_not_readable
      got = edit("r+") do |io|
        io.getc
        io.close
        [-> { io.pos }, -> { io.seek(0) }, -> { io.gets(3) }].map do |f|
          f.call.to_s
        rescue IOError => e
          e.message
        end
      end
      assert_equal ["closed stream"] * 3, got.first(3)
      got = edit("w") do |io|
        [io.gets(3)]
      rescue IOError => e
        [e.message]
      end
      assert_equal ["not opened for reading", ""], got
    end
  end

  # `bom|utf-8` skips UTF-8's byte order mark, which a spreadsheet's CSV starts with.
  class ByteOrderMarkTest < Minitest::Test
    #: (String) -> Array[String]
    def reads(content)
      path = File.join(Dir.tmpdir.to_s, "rugaroo_bom_#{Process.pid}")
      File.binwrite(path, content)
      [
        File.read(path, encoding: "bom|utf-8"), File.read(path, encoding: "BOM|UTF-8"), File.read(path, mode: "r:bom|utf-8"),
        File.read(path, mode: "rb:BOM|UTF-8"), IO.read(path, encoding: "bom|utf-8"), File.read(path, encoding: "bom|utf-8:utf-8"),
        File.open(path, "r:bom|utf-8") { |f| f.read.to_s }, File.open(path, encoding: "bom|utf-8") { |f| f.gets.to_s },
        File.read(path, 2, encoding: "bom|utf-8")
      ]
    ensure
      File.delete(path) if path
    end

    #: (String) -> Array[String]
    def kept(content)
      path = File.join(Dir.tmpdir.to_s, "rugaroo_bom_#{Process.pid}")
      File.binwrite(path, content)
      [File.read(path, encoding: "utf-8"), File.read(path), File.read(path, nil, 0, encoding: "bom|utf-8")]
    ensure
      File.delete(path) if path
    end

    def test_mark
      assert_equal ["id\n"] * 8 + ["id"], reads("\xEF\xBB\xBFid\n")
      assert_equal ["id\n"] * 8 + ["id"], reads("id\n")
      assert_equal [""] * 9, reads("\xEF\xBB\xBF").map(&:to_s)
      assert_equal ["\uFEFFid"] * 3, kept("\uFEFFid")
    end
  end

  # The open flags, lock and seek constants are on both IO and File.
  class ConstantsTest < Minitest::Test
    class Includes
      include File::Constants

      #: () -> Integer
      def flags = RDWR | CREAT
    end

    def test_both_classes
      assert_equal [File::RDONLY, File::WRONLY, File::RDWR, File::CREAT, File::EXCL, File::TRUNC, File::APPEND], [IO::RDONLY, IO::WRONLY, IO::RDWR, IO::CREAT, IO::EXCL, IO::TRUNC, IO::APPEND]
      assert_equal [File::NONBLOCK, File::NOCTTY, File::SYNC, File::DSYNC, File::NOFOLLOW], [IO::NONBLOCK, IO::NOCTTY, IO::SYNC, IO::DSYNC, IO::NOFOLLOW]
      assert_equal [0, 1, 2], [File::SEEK_SET, File::SEEK_CUR, File::SEEK_END]
      assert_equal [1, 2, 4, 8, "/dev/null", 2], [IO::LOCK_SH, IO::LOCK_EX, IO::LOCK_NB, IO::LOCK_UN, IO::NULL, IO::FNM_PATHNAME]
      assert_equal [File::RDWR, File::LOCK_EX, "/dev/null"], [File::Constants::RDWR, File::Constants::LOCK_EX, File::Constants::NULL]
      assert_equal File::RDWR | File::CREAT, Includes.new.flags
      assert_equal [true, true], [File.include?(File::Constants), IO.include?(File::Constants)]
    end

    def test_used
      path = File.join(Dir.tmpdir.to_s, "rugaroo_const_#{Process.pid}")
      File.open(path, IO::RDWR | IO::CREAT) { |f| f.write("abc") }
      assert_equal "c", File.open(path) { |f| f.seek(-1, File::SEEK_END); f.read }
      File.open(path, IO::WRONLY | IO::TRUNC) { |f| f << "z" }
      assert_equal "z", File.read(path)
    ensure
      File.delete(path) if path
    end
  end

  # File.write with an offset, a mode or a permission (decision 638)
  class FileWriteOptionsTest < Minitest::Test
    def refused
      yield
      nil
    rescue SystemCallError => e
      e.class
    end

    def test_write
      path = File.join(Dir.tmpdir.to_s, "rugaroo_write_#{Process.pid}")
      File.write(path, "abc")
      assert_equal [2, "abcde"], [File.write(path, "de", mode: "a"), File.read(path)]
      assert_equal [2, "aZZde"], [File.write(path, "ZZ", 1), File.read(path)]
      assert_equal [1, "QZZde"], [IO.write(path, "Q", 0), File.read(path)]
      assert_equal [1, "QZZd!"], [File.binwrite(path, "!", 4), File.read(path)]
      assert_equal [3, "new"], [File.write(path, "new", nil), File.read(path)]
      assert_equal [2, "nxy"], [File.write(path, "xy", 1, mode: "r+"), File.read(path)]
      assert_equal [2, "12"], [File.write(path, 12, perm: 0o600), File.read(path)]
      assert_equal "not opened for writing", assert_raises(IOError) { File.write(path, "x", mode: "r") }.message
      assert_equal [Errno::EINVAL, Errno::EEXIST], [refused { File.write(path, "x", -1) }, refused { File.write(path, "x", mode: "wx") }]
    ensure
      File.delete(path) if path
    end
  end

  class PathnameWriteOptionsTest < Minitest::Test
    def test_write
      Tempfile.create("rugaroo_pathname") do |t|
        f = Pathname.new(t.path)
        assert_equal [5, 2], [f.write("hello"), f.write(" x", mode: "a")]
        assert_equal [1, "Jello x"], [f.write("J", 0), f.read]
        assert_equal [1, "JQllo x"], [f.write("Q", 1, mode: "r+"), f.read]
      end
    end
  end

  class ReadlineOptionsTest < Minitest::Test
    def test_readline_takes_a_separator_and_a_limit
      Tempfile.create("rugaroo_readline") do |t|
        t.write("ab\ncd\nef")
        t.close
        File.open(t.path) do |f|
          assert_equal ["a", "b\n", "c", "d", "ef"], [f.readline("a"), f.readline, f.readline(1), f.readline(chomp: true), f.readline("x")]
          assert_raises(EOFError) { f.readline("x") }
        end
      end
    end

    def test_lines_with_an_encoding
      Tempfile.create("rugaroo_lines") do |t|
        t.write("\u{e9}\nb\n")
        t.close
        want = ["\u{e9}\n", "b\n"]
        assert_equal [want, want.map(&:chomp)], [File.readlines(t.path, encoding: "UTF-8"), IO.readlines(t.path, chomp: true, encoding: "bom|utf-8")]
        seen = []
        File.foreach(t.path, encoding: "UTF-8") { |l| seen << l }
        assert_equal want, seen
      end
    end
  end

  class TempfileOpenTest < Minitest::Test
    def test_open_answers_the_reopened_file
      t = Tempfile.new("rugaroo")
      t.print("a\nb\n")
      t.close
      f = t.open
      assert_equal File, f.class
      assert_equal ["a\n", "b\n"], [f.gets, t.gets]
      assert_equal "a\nb\n", t.open.read
      t.close!
    end
  end
end
