# rbs_inline: enabled

require "minitest/autorun"
require "yaml"
require "stringio"
require "tmpdir"

# YAML over go-yaml (decision 376): loads follow Psych's rules; a dump is checked by loading it back, since its text is rugaroo's emitter, not libyaml's.
module YamlTests
  #: () { () -> untyped } -> Class?
  def self.raised
    yield
    nil
  rescue Exception => e # rubocop:disable Lint/RescueException
    e.class
  end

  class ScalarTest < Minitest::Test
    def test_yaml_1_1_scalars
      h = YAML.load("a: yes\nb: Off\nc: ~\nd: Null\ne:\nf: 'yes'\ng: \"1\"\nh: y") #: Hash[String, untyped]
      assert_equal({ "a" => true, "b" => false, "c" => nil, "d" => nil, "e" => nil, "f" => "yes", "g" => "1", "h" => "y" }, h)
    end

    def test_numbers
      h = YAML.load("a: 017\nb: 0x_ff\nc: 0b11\nd: 1_000\ne: 1,000\nf: 08\ng: 0o17\nh: +12\ni: -0x1A") #: Hash[String, untyped]
      assert_equal({ "a" => 15, "b" => 255, "c" => 3, "d" => 1000, "e" => 1000, "f" => "08", "g" => "0o17", "h" => 12, "i" => -26 }, h)
      f = YAML.load("a: .5\nb: 1.\nc: 1_0.5\nd: 12e3\ne: 1.2e+3\nf: -.inf\ng: +.5") #: Hash[String, untyped]
      assert_equal({ "a" => 0.5, "b" => 1.0, "c" => 10.5, "d" => "12e3", "e" => 1200.0, "f" => -Float::INFINITY, "g" => 0.5 }, f)
    end

    def test_sexagesimal
      assert_equal [5400, 45_045, "1.5:30"], YAML.load("- 1:30\n- 12:30:45\n- 1.5:30")
    end

    def test_tags
      h = YAML.load("a: !!str 12\nb: !!int \"12\"\nc: !!float 1\nd: !!binary aGVsbG8=\ne: !local bar\nf: !!null ''\ng: !!int abc\nh: !binary aGk=\ni: !ruby/string 12\nj: !local \"1\"") #: Hash[String, untyped]
      assert_equal({ "a" => "12", "b" => 12, "c" => 1.0, "d" => "hello", "e" => "bar", "f" => nil, "g" => "abc", "h" => "hi", "i" => "12", "j" => 1 }, h)
    end

    def test_block_scalars
      h = YAML.load("lit: |\n  one\n  two\nfold: >\n  three\n  four\nkeep: |-\n  five\nmulti: plain\n  text\nesc: \"tab\\there\"") #: Hash[String, untyped]
      assert_equal({ "lit" => "one\ntwo\n", "fold" => "three four\n", "keep" => "five", "multi" => "plain text", "esc" => "tab\there" }, h)
    end

    def test_symbols
      assert_equal({ a: :b, "c" => :"d e" }, YAML.load(":a: :b\nc: :\"d e\""))
      assert_equal(Psych::DisallowedClass, YamlTests.raised { YAML.safe_load(":a: 1") })
      assert_equal({ a: 1 }, YAML.safe_load(":a: 1", permitted_classes: [Symbol], permitted_symbols: [:a]))
      assert_equal(Psych::DisallowedClass, YamlTests.raised { YAML.load(":b: 1", permitted_symbols: [:a]) })
    end

    def test_dates_and_times
      assert_equal(Psych::DisallowedClass, YamlTests.raised { YAML.load("d: 2001-12-14") })
      d = YAML.load("d: 2001-12-14", permitted_classes: [Date]) #: Hash[String, untyped]
      assert_equal "2001-12-14", d["d"].to_s
      assert_equal({ "x" => "2001-02-30" }, YAML.unsafe_load("x: 2001-02-30"))
      t = YAML.unsafe_load("a: 2001-12-14t21:59:43.10Z\nb: 2001-12-14 21:59:43.10 -5") #: Hash[String, untyped]
      assert_equal [true, 1_008_367_183, 100_000], [t["a"].utc?, t["a"].to_i, t["a"].usec]
      assert_equal [-18_000, 1_008_385_183], [t["b"].utc_offset, t["b"].to_i]
    end
  end

  class StructureTest < Minitest::Test
    def test_collections_keep_order
      h = YAML.load("z: 1\na:\n  - b: 1\n    c: [x, 'y', \"z\"]\n  - d\nm: {k: v}") #: Hash[String, untyped]
      assert_equal %w[z a m], h.keys
      assert_equal({ "z" => 1, "a" => [{ "b" => 1, "c" => %w[x y z] }, "d"], "m" => { "k" => "v" } }, h)
    end

    def test_mixed_keys
      assert_equal({ 1 => "a", "b" => "c", nil => 1, true => 2 }, YAML.load("1: a\nb: c\n~: 1\nyes: 2"))
      assert_equal({ 1 => "a", b: "c" }, YAML.load("1: a\nb: c", symbolize_names: true))
    end

    def test_duplicate_keys_last_wins
      assert_equal({ "a" => 2 }, YAML.load("a: 1\na: 2"))
    end

    def test_aliases_and_merge
      assert_equal(Psych::AliasesNotEnabled, YamlTests.raised { YAML.load("a: &x 1\nb: *x") })
      assert_equal(Psych::AliasesNotEnabled, YamlTests.raised { YAML.load("base: &b {x: 1}\nc:\n  <<: *b") })
      h = YAML.load("base: &b {x: 1, y: 2}\nc:\n  <<: *b\n  y: 3", aliases: true) #: Hash[String, untyped]
      assert_equal({ "x" => 1, "y" => 3 }, h["c"])
      a = YAML.unsafe_load("- &a [1, 2]\n- *a") #: Array[untyped]
      assert_same a[0], a[1]
      assert_equal({ "<<" => 5, "a" => 1 }, YAML.load("<<: 5\na: 1"))
      assert_equal({ "b" => { "c" => 1 }, "d" => { "c" => 1 } }, YAML.load("b: &x {c: 1}\nd:\n  '<<': *x", aliases: true))
      assert_equal({ "<<" => [1] }, YAML.load("<<: [1]"))
    end

    def test_empty_documents
      assert_nil YAML.load("")
      assert_nil YAML.load("# only a comment")
      assert_nil YAML.load("--- ~")
      assert_equal false, YAML.unsafe_load("")
      assert_nil YAML.unsafe_load("---\n")
      assert_equal 3, YAML.load("", fallback: 3)
      assert_equal({}, YAML.load("{}"))
      assert_equal [], YAML.load("[]")
    end

    def test_streams
      assert_equal 1, YAML.load("--- 1\n--- 2")
      assert_equal [1, { "a" => 2 }], YAML.load_stream("--- 1\n--- {a: 2}")
    end

    def test_freeze
      h = YAML.load("a: [1]", freeze: true) #: Hash[String, untyped]
      assert_equal [true, true], [h.frozen?, h["a"].frozen?]
    end
  end

  class ErrorTest < Minitest::Test
    def test_syntax_error
      err = nil #: Psych::SyntaxError?
      begin
        YAML.load("a: [1\nb: 2")
      rescue Psych::SyntaxError => e
        err = e
      end
      assert_equal [Psych::SyntaxError, true, true], [err.class, err.is_a?(Psych::Exception), err.is_a?(RuntimeError)]
      assert_equal true, err&.message&.start_with?("(<unknown>): ")
    end

    def test_filename_in_message
      msg = ""
      begin
        YAML.load("a: [1", filename: "conf.yml")
      rescue Psych::SyntaxError => e
        msg = e.message
      end
      assert_equal true, msg.start_with?("(conf.yml): ")
    end

    def test_object_tag
      assert_equal(Psych::DisallowedClass, YamlTests.raised { YAML.load("x: !ruby/object:Foo {a: 1}") })
    end
  end

  class DumpTest < Minitest::Test
    def test_round_trip
      strs = ["", " x", "yes", "No", "~", "null", "1", "1.5", "017", "1:30", ":sym", "- a", "a: b", "a #b", "#c", "&a", "*a", "!t", "'q'", "[a]", "a,b",
              "line\nnext", "line\nnext\n", " lead\nx", "trail\n\n", "é ü", "2001-12-14", ".inf", "1_000", "it's", "---", "<<", "\n", "\n\n",
              "\xff".b]
      data = { "strs" => strs, "syms" => [:a, :"b c", :yes], "nums" => [0, -5, 1.0, -2.5, 1e20, Float::INFINITY],
               "nest" => [[1, [2]], { "k" => { "k2" => [nil, true] } }, [], {}], 1 => "int key", :s => "sym key", nil => "nil key" }
      assert_equal data, YAML.unsafe_load(YAML.dump(data))
      assert_equal data, YAML.unsafe_load(data.to_yaml)
      ["a\n---\nb", " a\nb", "x\ny\n", { "<<" => 1 }].each { |o| assert_equal o, YAML.unsafe_load(YAML.dump(o)) }
      assert_nil YAML.unsafe_load(YAML.dump(nil))
    end

    def test_scalars_and_header
      assert_equal [true, true, true], [YAML.dump(1).start_with?("---"), YAML.dump([1]).start_with?("---\n"), "x".to_yaml.end_with?("\n")]
      assert_equal "yes", YAML.load("yes".to_yaml)
      assert_equal [1, "2"], YAML.load([1, "2"].to_yaml)
    end

    def test_dump_to_io
      io = StringIO.new
      YAML.dump({ "a" => 1 }, io)
      assert_equal({ "a" => 1 }, YAML.load(io.string))
    end

    def test_load_file
      path = File.join(Dir.tmpdir, "rugaroo_yaml_test_#{Process.pid}.yml")
      File.write(path, { "name" => "x", "list" => [1, 2] }.to_yaml)
      assert_equal({ "name" => "x", "list" => [1, 2] }, YAML.load_file(path))
      assert_equal({ "name" => "x", "list" => [1, 2] }, YAML.safe_load_file(path))
    ensure
      File.delete(path) if path && File.exist?(path)
    end
  end

  # safe_dump and safe_load refuse the same classes, symbols and aliases as Psych's.
  class SafeTest < Minitest::Test
    Row = Struct.new(:id)
    class Plain; end
    class Names < Array; end

    #: () { () -> untyped } -> String
    def refusal
      "no refusal: #{yield.inspect}"
    rescue Psych::Exception => e
      "#{e.class}: #{e.message}"
    end

    #: (String) -> String
    def dump_refusal(name) = "Psych::DisallowedClass: Tried to dump unspecified class: #{name}"

    #: (String) -> String
    def load_refusal(name) = "Psych::DisallowedClass: Tried to load unspecified class: #{name}"

    def test_dump_core
      assert_equal "---\na:\n- 1\n- 2.5\n-\n- true\n- x\n", YAML.safe_dump({ "a" => [1, 2.5, nil, true, "x"] })
    end

    def test_dump_symbols
      assert_equal dump_refusal("Symbol(:a)"), refusal { YAML.safe_dump({ a: 1 }) }
      assert_equal dump_refusal("Symbol(:b)"), refusal { YAML.safe_dump({ "a" => [:b] }) }
      assert_equal dump_refusal("Symbol(:c)"), refusal { YAML.safe_dump({ a: :c }, permitted_symbols: %i[a b]) }
      assert_equal "---\n:a: :b\n", YAML.safe_dump({ a: :b }, permitted_symbols: %i[a b])
      assert_equal "---\n:a: :b\n", YAML.safe_dump({ a: :b }, permitted_classes: [Symbol])
      assert_equal "---\na:\n  b: 1\n", YAML.safe_dump({ a: { b: 1 } }, stringify_names: true)
      assert_equal dump_refusal("Symbol(:b)"), refusal { YAML.safe_dump({ a: :b }, stringify_names: true) }
    end

    def test_dump_classes
      day = Date.new(2020, 1, 2)
      assert_equal dump_refusal("Date"), refusal { YAML.safe_dump([day]) }
      assert_equal "---\n- 2020-01-02\n", YAML.safe_dump([day], permitted_classes: [Date])
      assert_equal dump_refusal("Time"), refusal { YAML.safe_dump(Time.utc(2020), permitted_classes: [Date]) }
      assert_equal dump_refusal("YamlTests::SafeTest::Row"), refusal { YAML.safe_dump(Row.new(1)) }
      assert_equal dump_refusal("YamlTests::SafeTest::Plain"), refusal { YAML.safe_dump({ "a" => Plain.new }) }
      assert_equal dump_refusal("YamlTests::SafeTest::Names"), refusal { YAML.safe_dump(Names.new) }
      assert_equal dump_refusal("Range"), refusal { YAML.safe_dump(1..2) }
    end

    def test_dump_aliases
      list = [1, 2]
      twice = [list, list]
      assert_equal "Psych::BadAlias: Tried to dump an aliased object", refusal { YAML.safe_dump(twice) }
      assert_equal "---\n- &1\n  - 1\n  - 2\n- *1\n", YAML.safe_dump(twice, aliases: true)
      assert_equal "---\nx: &1\n- 1\n- 2\nz: *1\n", YAML.dump({ "x" => list, "z" => list })
      assert_equal "Psych::AliasesNotEnabled", refusal { YAML.load(YAML.dump(twice)) }[/\A[\w:]+[a-z]/]
      back = YAML.unsafe_load(YAML.dump(twice))
      assert_same back[0], back[1]
      word = "w"
      assert_equal "---\n- w\n- w\n", YAML.safe_dump([word, word])
      loop_list = [] #: Array[untyped]
      loop_list << loop_list
      assert_equal "--- &1\n- *1\n", YAML.dump(loop_list)
      assert_equal "Psych::BadAlias: Tried to dump an aliased object", refusal { YAML.safe_dump(loop_list) }
    end

    def test_dump_to_io
      io = StringIO.new
      YAML.safe_dump({ a: 1 }, io, permitted_symbols: [:a])
      assert_equal dump_refusal("Symbol(:b)"), refusal { YAML.safe_dump({ b: 1 }, io) }
      assert_equal "---\n:a: 1\n", io.string
    end

    def test_load_tags
      {
        "!ruby/object:Foo {a: 1}" => "Foo", "!ruby/object {}" => "Object", "!ruby/struct {a: 1}" => "Struct", "!ruby/struct:Foo {a: 1}" => "Foo",
        "!ruby/class String" => "String", "!ruby/module Kernel" => "Kernel", "!ruby/exception {message: x}" => "Exception", "!ruby/exception:Foo {message: x}" => "Foo",
        "!ruby/hash:Foo {a: 1}" => "Foo", "!map:Foo {a: 1}" => "Foo", "!ruby/array:Foo [1]" => "Foo", "!seq:Foo [1]" => "Foo", "!ruby/string:Foo x" => "Foo", "!str:Foo x" => "Foo",
        "!set {a: }" => "Psych::Set", "!!set {a: }" => "Psych::Set", "!omap {a: 1}" => "Psych::Omap", "!ruby/range 1..2" => "Range", "!ruby/regexp /a/" => "Regexp",
        "!ruby/object:Rational {numerator: 1, denominator: 2}" => "Rational", "!ruby/object:BigDecimal 1" => "BigDecimal", "!ruby/marshalable:Foo {a: 1}" => "Foo",
        "!ruby/hash-with-ivars:Foo {}" => "Foo", "!ruby/sym a" => "Symbol", "!ruby/object:Foo 2020-01-02" => "Date"
      }.each { |src, name| assert_equal load_refusal(name), refusal { YAML.safe_load("--- #{src}") }, src }
    end

    def test_load_tags_of_core_values
      {
        "!omap\n- a: 1\n- b: 2" => { "a" => 1, "b" => 2 }, "!ruby/object:Hash {a: 1}" => { "a" => 1 }, "!ruby/hash {a: 1}" => { "a" => 1 }, "!foo {a: 1}" => { "a" => 1 },
        "!ruby/string {str: x}" => "x", "!str 1" => "1", "!float 1" => 1.0, "!ruby/object:Foo x" => "x", "!ruby/marshalable:Foo [1]" => [1],
        "!ruby/hash-with-ivars {elements: {a: 1}, ivars: {}}" => { "a" => 1 }, "!!int '3'" => 3
      }.each { |src, value| assert_equal [value], [YAML.safe_load("--- #{src}")], src }
    end

    def test_load_symbols
      assert_equal load_refusal("Symbol"), refusal { YAML.safe_load(":a") }
      assert_equal load_refusal("Symbol"), refusal { YAML.load("- :a\n- :b", permitted_symbols: [:a]) }
      assert_equal load_refusal("Symbol"), refusal { YAML.safe_load(":a", permitted_symbols: [:a]) }
      assert_equal :a, YAML.safe_load(":a", permitted_classes: ["Symbol"], permitted_symbols: [:a])
    end
  end
end
