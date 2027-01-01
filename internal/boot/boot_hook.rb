# Boot-snapshot tracing hook (docs/design.md decision 161).
#
# Loaded with `ruby -I <hookdir> -r boot_hook <entry>` before the program's
# own requires. It records what a boot does that the compiler cannot read from
# source: methods built by define_method or a string eval, the files autoload
# actually loaded, every class/ancestor defined, and the objects held in class
# state. The manifest is written as JSON to the file named by RUGAROO_BOOT_OUT.

require "rbconfig" # RubyGems loads it anyway

module RugarooBoot
  @classes = {} # name => { name:, super:, path:, line: }
  @define_methods = [] # { owner:, name:, file:, line:, source: }
  @dm_owners = []      # the class each of them is on, by index
  @dm_bindings = []    # the binding its block closes over, by index
  @aliases = []        # { owner:, singleton:, name:, old:, file:, line: }
  @includes = []       # { owner:, site:, module:, file:, line: }
  @evals = []          # { file:, line:, source:, caller: }
  @autoloads = []      # { owner:, const:, path:, registered: }
  @features = nil

  class << self
    attr_reader :classes, :define_methods, :aliases, :evals, :autoloads, :pid

    # Valid UTF-8, since JSON raises on a binary or invalid String.
    def text(s)
      s.is_a?(String) ? s.dup.force_encoding(Encoding::UTF_8).scrub : s
    end

    def install
      @pid = $$
      require "coverage"
      Coverage.start(branches: true) # which arm of each load-time if boot took (decision 201)
      @features = $LOADED_FEATURES.dup
      change_env(ENV.delete("RUGAROO_BOOT_ENV").to_s)
      install_env # before the traces, which would see its methods
      install_class_trace
      install_define_method
      install_alias_method
      install_attrs
      install_include
      install_evals
      install_const_set
      install_autoload
      install_private_constant
      @delegators = {}
      move_clock if ENV["RUGAROO_BOOT_CHECK"]
    end

    # The boot that is compared gives each variable the program or a gem read another value (decision 628), from lines of
    # "action text name", none of them its value now: unset it, set it to the text, or put the text after what it holds.
    def change_env(changes)
      changes.each_line(chomp: true) do |change|
        action, text, name = change.split(" ", 3)
        case action
        when "unset" then ENV.delete(name)
        when "set" then ENV[name] = text
        when "append" then ENV[name] = "#{ENV.fetch(name, nil)}#{text}"
        end
      end
    end

    ENV_NAMED = %i[[] fetch key? include? has_key? member? assoc delete].freeze
    ENV_LISTED = %i[values_at slice].freeze
    ENV_WHOLE = %i[to_h to_hash to_a each each_pair each_value values map flat_map filter_map collect select filter reject find detect
                   find_all partition any? all? invert key rassoc sort sort_by min_by max_by reduce inject each_with_object
                   each_with_index group_by inspect except].freeze

    # Which environment variables code outside MRI's own library reads, and where: names only, never a value (decision 628).
    def install_env
      @env_order = {} # each name, the one read last at the end
      @env_reads = {} # [name, path, line] => whether it raises when unset
      @env_lines = {} # "path:line" => what that line reads
      ENV.singleton_class.prepend(Module.new do
        ENV_NAMED.each do |m|
          define_method(m) do |*args, &blk|
            ::RugarooBoot.record_env(args.first(1), m == :fetch && args.size == 1 && !blk) # not fetch's default, which may be a value
            super(*args, &blk)
          end
        end
        ENV_LISTED.each do |m|
          define_method(m) do |*args|
            ::RugarooBoot.record_env(args, false)
            super(*args)
          end
        end
        (ENV_WHOLE & ENV.methods).each do |m|
          define_method(m) do |*args, &blk|
            ::RugarooBoot.record_env(["*"], false)
            super(*args, &blk)
          end
        end
      end)
    end

    STD_DIRS = [RbConfig::CONFIG["rubylibdir"], RbConfig::CONFIG["archdir"]].map { |d| "#{d}/" }.freeze

    def record_env(names, strict)
      at = caller_locations(2, 1)&.first
      return if at.nil? || at.path.start_with?("<internal:", __FILE__, *STD_DIRS)

      names.grep(::String).each do |name|
        name = text(name)
        @env_order.delete(name)
        @env_order[name] = true
        key = [name, at.path, at.lineno]
        (@env_lines["#{at.path}:#{at.lineno}"] ||= []) << { "name" => name, "file" => at.path, "line" => at.lineno } unless @env_reads.key?(key)
        @env_reads[key] ||= strict
      end
    end

    # What the lines of the calls now running read of the environment, up to the file being loaded: the argument of a
    # macro (`setting :verbose, ENV["VERBOSE"] == "1"`) is most likely made from it, whatever it came out as.
    def env_of_calls
      return [] if @env_lines.empty?

      out = []
      caller_locations(2).each do |l|
        out |= @env_lines["#{l.path}:#{l.lineno}"] || []
        break if l.label == "<top (required)>" || l.label == "<main>"
      end
      out
    end

    def env_reads = @env_reads.map { |(name, path, line), strict| { "name" => name, "file" => path, "line" => line, "strict" => strict } }

    # The host's and the user's names, in the boot that is compared (decision 628).
    def move_host
      return unless ENV["RUGAROO_BOOT_HOST"]

      if !@host_moved && defined?(::Socket.gethostname)
        @host_moved = true
        ::Socket.singleton_class.prepend(Module.new { def gethostname = "#{super}-rugaroo" })
      end
      return if @login_moved || !defined?(::Etc.getlogin)

      @login_moved = true
      ::Etc.singleton_class.prepend(Module.new { def getlogin = "#{super}-rugaroo" })
    end

    # The boot whose captures are compared with the first one's (decision 626) runs with another date and time of day, so
    # a year or a whole second a gem keeps differs too: over a year, a month, a day, an hour, a minute and a second on.
    CLOCK_DAYS = 397
    CLOCK_SECONDS = 3661

    def move_clock
      Time.singleton_class.prepend(Module.new { def now(...) = super + (CLOCK_DAYS * 86_400) + CLOCK_SECONDS })
    end

    def move_dates
      return if @dates_moved || !ENV["RUGAROO_BOOT_CHECK"] || !defined?(::Date.today) || !defined?(::DateTime.now)

      @dates_moved = true
      ::Date.singleton_class.prepend(Module.new { def today(...) = super + CLOCK_DAYS })
      ::DateTime.singleton_class.prepend(Module.new { def now(...) = super + CLOCK_DAYS + Rational(CLOCK_SECONDS, 86_400) })
    end

    attr_reader :delegators

    # Forwardable's delegated names by call site, for a list built at load time (`*(DSL_METHODS - [:x])`, decision 204).
    def install_forwardable
      return if @forwardable_hooked || !defined?(::Forwardable) || !::Forwardable.method_defined?(:def_delegators) # not while forwardable.rb itself loads

      @forwardable_hooked = true
      ::Forwardable.prepend(Module.new do
        (%i[def_delegators def_instance_delegators] & ::Forwardable.instance_methods(false)).each do |m|
          define_method(m) do |accessor, *methods|
            loc = caller_locations(1, 1).first
            ::RugarooBoot.delegators["#{loc.path}:#{loc.lineno}"] ||= methods.map(&:to_s) if loc
            super(accessor, *methods)
          end
        end
      end)
    end

    # Module#constants omits private ones; const_classes needs them too.
    def install_private_constant
      @private_constants = Hash.new { |h, k| h[k] = [] }.compare_by_identity # a module may define its own hash
      Module.prepend(Module.new do
        def private_constant(*names)
          ::RugarooBoot.private_constants[self].concat(names)
          super
        end
      end)
    end

    def private_constants = @private_constants

    def install_class_trace
      @class_tp = TracePoint.new(:class) do |tp|
        install_forwardable
        move_dates
        move_host
        klass = tp.self
        next unless klass.is_a?(Class) || klass.is_a?(Module)

        name = safe_name(klass)
        next if name.nil? || name.empty? || @classes.key?(name)

        @classes[name] = { "name" => name, "super" => safe_name(klass.is_a?(Class) ? klass.superclass : nil),
                           "path" => tp.path, "line" => tp.lineno }
      end
      @class_tp.enable
    end

    # TracePoints, not a prepended wrapper: MRI's define_method reads the caller's scope (`module_function` makes
    # it a module function too), which a wrapper's `super` would hide. The caller's locals come from the last :line
    # event when it is the define_method call's own line: what the block captures, recorded when it is a literal
    # (decision 198).
    def install_define_method
      @line_bindings = {} # the latest binding of each executed line: a define_method call's own, though its args ran other lines
      @line_tp = TracePoint.new(:line) { |tp| @line_bindings["#{tp.path}:#{tp.lineno}"] = tp.binding }
      @line_tp.enable
      calls = []
      @define_method_tp = TracePoint.new(:c_call, :c_return) do |tp|
        next unless tp.method_id == :define_method || tp.method_id == :define_singleton_method

        if tp.event == :c_call
          b = @line_bindings["#{tp.path}:#{tp.lineno}"]
          calls << [tp.path, tp.lineno, b]
          next
        end
        path, line, b = calls.pop
        name = tp.return_value
        owner = tp.method_id == :define_singleton_method ? tp.self.singleton_class : tp.self
        next unless owner.is_a?(Module) && name.is_a?(Symbol)

        singleton = owner.singleton_class?
        named = singleton ? owner.attached_object : owner
        m = (owner.instance_method(name) rescue nil)
        from = m && m.original_name != name ? m.owner : nil
        blk = passed_block(m, path, line, b)
        @dm_owners << owner
        @dm_bindings << (closed = blk ? (blk.binding rescue nil) : b)
        @define_methods << {
          "owner" => safe_name(named), "singleton" => singleton, "name" => name.to_s, "file" => path, "line" => line,
          "source" => nil, "seq" => next_seq, "from" => safe_name(from), "private" => owner.private_method_defined?(name),
          "module_function" => !singleton && named.singleton_class.method_defined?(name) &&
                               named.singleton_class.instance_method(name).source_location == m&.source_location,
          "captures" => captures(closed), "env" => env_of_calls,
          "block" => blk && "#{blk.source_location[0]}:#{blk.source_location[1]}"
        }
      end
      @define_method_tp.enable
    end

    # The Proc of a `define_method(name, &block)` (Sinatra's `set`, Mustermann's `on`): the method is that block, so its
    # place and its own captured locals are what the compiler needs, not the call's (decision 603). nil for a literal
    # block, which starts on the call's line.
    def passed_block(m, path, line, b)
      loc = m&.source_location
      return if loc.nil? || b.nil? || (loc[0] == path && loc[1] == line)

      b.local_variables.each do |v|
        value = b.local_variable_get(v)
        return value if Proc === value && value.source_location == loc
      end
      nil
    end

    # What boot's define_method calls left behind: a passed block whose method was removed again (Sinatra's
    # generate_method keeps the UnboundMethod only) is no method of the class.
    # Each has the visibility it ended with: `define_method(meth, &block); private meth`.
    def kept_define_methods
      @define_methods.each_with_index { |d, i| d["private"] = @dm_owners[i].private_method_defined?(d["name"]) }
      @define_methods.each_with_index.reject do |d, i|
        d["block"] && !@dm_owners[i].method_defined?(d["name"]) && !@dm_owners[i].private_method_defined?(d["name"])
      end.map(&:first)
    end

    # A local two blocks close over is one variable. Which are the same: each is filled with a token of its own, and one
    # already filled is the one another binding filled. Every define_method entry gets the numbers of its own (decision 611).
    def number_cells
      token = Struct.new(:id)
      held = []
      @define_methods.zip(@dm_bindings) do |d, b|
        next unless b

        d["cells"] = b.local_variables.to_h do |v|
          value = b.local_variable_get(v)
          unless token === value
            held << [b, v, value]
            value = b.local_variable_set(v, token.new(held.size))
          end
          [v.to_s, value.id]
        end
      end
    ensure
      held&.each { |b, v, value| b.local_variable_set(v, value) }
    end

    # Each alias_method MRI ran, by its caller's line: a computed name (`%w[b i].each { |t| alias_method("convert_#{t}", :convert_em) }`)
    # becomes the alias it made (decision 330). The old name is the alias's original_name, read after the call.
    def install_alias_method
      @alias_tp = TracePoint.new(:c_return) do |tp|
        next unless tp.method_id == :alias_method && Module === tp.self && tp.return_value.is_a?(Symbol)

        owner = tp.self
        m = (owner.instance_method(tp.return_value) rescue next)
        singleton = owner.singleton_class?
        @aliases << { "owner" => safe_name(singleton ? owner.attached_object : owner), "singleton" => singleton,
                      "name" => tp.return_value.to_s, "old" => m.original_name.to_s, "file" => tp.path, "line" => tp.lineno }
      end
      @alias_tp.enable
    end

    # Each attr_reader, attr_writer and attr_accessor call, and where a remove_method took one of theirs away: Roda's
    # opt_attr_reader makes a reader, aliases it and removes the first name (decision 612).
    def install_attrs
      @attrs = []
      @attr_tp = TracePoint.new(:c_return) do |tp|
        owner = tp.self
        next unless Module === owner && !owner.singleton_class?

        case tp.method_id
        when :attr_reader, :attr_writer, :attr_accessor
          Array(tp.return_value).each { |name| @attrs << { owner: owner, name: name, file: tp.path, line: tp.lineno } }
        when :remove_method
          gone = @attrs.select { |a| a[:owner].equal?(owner) && !a[:gone] && !method_in?(owner, a[:name]) }
          gone.each { |a| a[:gone] = { "file" => tp.path, "line" => tp.lineno } }
        end
      end
      @attr_tp.enable
    end

    def method_in?(owner, name) = owner.method_defined?(name, false) || owner.private_method_defined?(name, false)

    # The accessors those calls left, by the name they ended under and the one that says which ivar they are for.
    def attrs
      @attrs.group_by { |a| a[:owner] }.flat_map do |owner, made|
        next [] unless (named = safe_name(owner))

        kept = (owner.instance_methods(false) + owner.private_instance_methods(false)).group_by { |m| owner.instance_method(m).original_name }
        made.flat_map do |a|
          at = { "owner" => named, "file" => a[:file], "line" => a[:line], "removed" => a[:gone] }
          names = kept[a[:name]] || []
          names.map { |m| at.merge("name" => m.to_s, "attr" => a[:name].to_s, "private" => owner.private_method_defined?(m)) }
        end
      end
    end

    # Each module an `include` or `extend` call added during boot (decisions 331, 612): a method's `send(:include, filter)` (liquid's
    # Strainer.add_filter) names its module only at run time. An anonymous class is named by its Class.new call site.
    def install_include
      @anon_sites = {}.compare_by_identity
      stack = []
      @include_tp = TracePoint.new(:c_call, :c_return) do |tp|
        case tp.method_id
        when :initialize # not :new, which MRI 4 inlines for a blockless `Class.new(k)`
          @anon_sites[tp.self] ||= "#{tp.path}:#{tp.lineno}" if tp.event == :c_return && Class === tp.self
        when :include, :extend
          next unless Module === tp.self

          owner = tp.self
          into = tp.method_id == :extend ? owner.singleton_class : owner
          if tp.event == :c_call
            stack << MOD_ANCESTORS.bind_call(into)
            next
          end
          before = stack.pop || []
          (MOD_ANCESTORS.bind_call(into) - before).each do |m|
            next if m.is_a?(Class)

            @includes << { "owner" => MOD_NAME.bind_call(owner), "site" => @anon_sites[owner],
                           "module" => MOD_NAME.bind_call(m), "extend" => tp.method_id == :extend, "file" => tp.path, "line" => tp.lineno }
          end
        end
      end
      @include_tp.enable
    end

    # Each kind of class a `Class.new(k)` call made: its site, its parent (a name, or the kind that made it) and the modules
    # it ended up including, outermost last. One row per kind, however many the program made.
    def run_classes
      kinds = {}.compare_by_identity
      rows = {}
      @anon_sites.each do |k, site| # in creation order: a parent is before its subclasses
        sup = k.superclass
        parent = kinds[sup] || MOD_NAME.bind_call(sup)
        mods = (k.included_modules - sup.included_modules).map { |m| MOD_NAME.bind_call(m) }.reverse
        next if parent.nil? || mods.include?(nil)

        key = "#{site}<#{parent}+#{mods.join(",")}"
        kinds[k] = key
        rows[key] ||= { "key" => key, "site" => site, "parent" => (parent unless kinds[sup]), "parent_key" => kinds[sup], "modules" => mods }
      end
      rows.values
    end

    # The caller's locals as Ruby expressions: a literal for plain data, else the constant that holds the same object.
    def captures(b)
      return {} unless b

      nesting = (b.eval("Module.nesting") rescue [])
      b.local_variables.each_with_object({}) do |v, out|
        value = b.local_variable_get(v)
        lit = literal(value) || held_by_constant(value, nesting) || (Mutex === value ? "::Mutex.new" : nil)
        out[v.to_s] = lit if lit
      end
    end

    # `M::C`, `M::C.fetch(key)` or `M::C[i]` when a constant of the lexical scope holds value itself.
    def held_by_constant(value, nesting)
      nesting.each do |mod|
        next unless (name = safe_name(mod))

        mod.constants(false).each do |c|
          next if mod.autoload?(c, false) # resolving it would load a file the program never did (decision 404)

          obj = (mod.const_get(c, false) rescue next)
          return "#{name}::#{c}" if obj.equal?(value)

          case obj
          when Hash
            obj.each { |k, e| return "#{name}::#{c}.fetch(#{literal(k)})" if e.equal?(value) && literal(k) }
          when Array
            obj.each_with_index { |e, i| return "#{name}::#{c}[#{i}]" if e.equal?(value) }
          end
        end
      end
      nil
    end

    def literal(x, depth = 0)
      return nil if depth > 6

      case x
      when Float then x.nan? ? "Float::NAN" : x.infinite? ? "#{"-" if x < 0}Float::INFINITY" : x.inspect # NaN/Infinity inspect as bare words
      when nil, true, false, Integer, Symbol then x.inspect
      when Module then (n = MOD_NAME.bind_call(x)) && (Object.const_get(n) rescue nil).equal?(x) ? "::#{n}" : nil
      when Proc then (loc = x.source_location) ? "#{x.lambda? ? "lambda" : "proc"}@#{loc[0]}:#{loc[1]}" : nil # rebuilt from its literal block
      when String then x.size > 100_000 ? nil : x.inspect
      when Array
        parts = x.map { |e| literal(e, depth + 1) }
        parts.all? ? "[#{parts.join(", ")}]" : nil
      when Hash
        parts = x.map { |k, e| (kl = literal(k, depth + 1)) && (el = literal(e, depth + 1)) && "#{kl} => #{el}" }
        parts.all? ? "{#{parts.join(", ")}}" : nil
      when ::Set
        parts = x.map { |e| literal(e, depth + 1) }
        parts.all? ? "::Set[#{parts.join(", ")}]" : nil
      end
    end

    # What each eval method is recorded as: a named module's class_eval or instance_eval, or a plain eval (decision 204).
    EVAL_KINDS = { eval: "eval", class_eval: "class_eval", module_eval: "class_eval", instance_eval: "instance_eval" }.freeze

    # A string eval reaches the compiler only through the manifest. TracePoints, not a prepended wrapper: MRI looks up
    # the constants and locals of the String where the method is called from, which a wrapper's `super` would be
    # (Sequel's `module_eval("def >(o) BooleanExpression.new(...) end")`). The call gives the receiver and the caller,
    # and the event after it the source, or for a class_eval its block.
    def install_evals
      call = nil
      @eval_tp = TracePoint.new(:c_call, :b_call, :script_compiled) do |tp|
        case tp.event
        when :c_call
          kind = EVAL_KINDS[tp.method_id]
          call = kind && tp.defined_class != ::Binding ? [kind, tp.self, "#{tp.path}:#{tp.lineno}", ::Thread.current] : nil
        when :script_compiled
          if call && tp.eval_script && call[3] == ::Thread.current
            code = tp.instruction_sequence
            named = !code.path.start_with?("(eval at ") # neither file nor line was given
            record_eval(tp.eval_script, named ? code.path : nil, named ? code.first_lineno : nil, *call[0, 3])
          end
          call = nil
        else
          if call && call[3] == ::Thread.current && (call[0] == "class_eval" || call[0] == "instance_eval" && Module === call[1])
            record_block_eval(tp.path, tp.lineno, call[1], call[0])
          end
          call = nil
        end
      end
      @eval_tp.enable
    end

    # `Sets.const_set(name, set)` at load time (rubocop-ast names each NodePattern set as it compiles a pattern): a
    # constant no source line writes. One whose value is a plain literal is recorded as the `NAME = value` its module
    # would have evaluated, so the compiler declares it there (decisions 204, 444). A name the module already has is
    # left alone: its source assigns it.
    def install_const_set
      Module.prepend(Module.new do
        def const_set(name, value)
          fresh = begin
            !const_defined?(name, false)
          rescue ::StandardError
            false
          end
          ::RugarooBoot.record_const_set(self, name, value) if fresh
          super
        end
      end)
    end

    def record_const_set(mod, name, value)
      named = safe_name(mod)
      lit = literal(value)
      return unless named && lit && name.to_s.match?(/\A[A-Z][A-Za-z0-9_]*\z/)

      lit = "#{lit}.freeze" if value.frozen? && (value.is_a?(::Array) || value.is_a?(::Hash) || value.is_a?(::Set) || value.is_a?(::String))
      loc = caller_locations(2, 1).first
      return unless loc

      @evals << { "file" => loc.path, "line" => loc.lineno, "source" => "#{name} = #{lit}\n", "kind" => "const_set", "self" => named,
  "env" => env_of_calls, "caller" => "#{loc.path}:#{loc.lineno}" }
    end

    def install_autoload
      hook = Module.new do
        def autoload(name, path)
          ::RugarooBoot.record_autoload(self, name, path)
          super(name, path)
        end
      end
      Module.prepend(hook)
    end

    # The order boot made methods in, across evals and define_method calls: the last of a name is the one it left.
    def next_seq = @seq = (@seq || 0) + 1

    # What was evaluated, where the caller placed it, on what, and where it was called.
    def record_eval(src, file, line, kind, recv, from)
      named = Module === recv && kind != "eval" ? safe_name(recv) : nil
      if kind == "class_eval" && recv.singleton_class? && Module === recv.attached_object
        # `singleton_class.class_eval("def x() ...")` (Sinatra's define_singleton): the defs are the class's own methods,
        # as an instance_eval of the class makes them
        kind = "instance_eval"
        named = safe_name(recv.attached_object)
      end
      @evals << { "file" => text(file), "line" => line, "source" => text(src), "kind" => kind, "self" => named, "seq" => next_seq,
                  "env" => env_of_calls, "caller" => from }
    end

    # `klass.class_eval do def x ... end end` on a module the caller computed: the block's location, compiled into
    # that module as its body (decision 204). `Klass.instance_eval { def x ... end }`: its defs are klass's own methods.
    def record_block_eval(path, line, recv, kind)
      named = safe_name(recv)
      return unless path && named

      @evals << { "file" => path, "line" => line, "source" => nil, "kind" => "#{kind}_block", "self" => named, "seq" => next_seq,
                  "caller" => "#{path}:#{line}" }
    end

    def record_autoload(owner, name, path)
      @autoloads << { "owner" => safe_name(owner), "const" => name.to_s,
                      "path" => text(path), "registered" => true }
    end

    def safe_name(obj)
      return nil if obj.nil?

      Module === obj ? MOD_NAME.bind_call(obj) : obj.to_s # not obj.name: a module may define its own (REXML::Functions.name)
    rescue StandardError
      nil
    end

    def resolve_autoloads
      @autoloads.map do |a|
        owner = RugarooBoot.const_at(a["owner"])
        pending = owner.respond_to?(:autoload?) ? owner.autoload?(a["const"]) : nil
        resolved = owner && pending.nil?
        loaded = nil
        if resolved
          base = a["path"].to_s
          loaded = $LOADED_FEATURES.find { |f| f.end_with?("/#{base}.rb") || f == "#{base}.rb" }
        end
        a.merge("resolved" => !!resolved, "loaded" => loaded)
      end
    end

    def class_state
      out = []
      @classes.each_key do |name|
        owner = RugarooBoot.const_at(name)
        next unless owner.is_a?(Module)

        owner.instance_variables.each do |ivar|
          value = owner.instance_variable_get(ivar)
          out << describe_state(name, ivar.to_s, value)
        end
      end
      out
    end

    def describe_state(owner, ivar, value)
      kind = safe_name(value.class)
      recreate = value.is_a?(Mutex) || value.is_a?(Queue)
      desc = case value
             when Mutex, Queue then "<#{kind}>"
             when Hash then "Hash(size=#{value.size}, default=#{!value.default.nil? || !value.default_proc.nil?})"
             when Array then "Array(size=#{value.size})"
             else kind.to_s # never a String's text: it may be a secret (decision 628)
             end
      { "owner" => owner, "ivar" => ivar, "kind" => kind, "desc" => desc,
        "recreate" => recreate, "frozen" => value.frozen? }
    end

    # Every if/unless boot reached: its arms' counts, by file and the keyword's line and column.
    def branches
      out = []
      Coverage.result.each do |file, cov|
        (cov[:branches] || {}).each do |(kind, _, line, col), arms|
          next unless %i[if unless case].include?(kind)

          counts = arms.to_h { |(arm, *), n| [arm.to_s, n] }
          out << { "file" => file, "line" => line, "col" => col, "kind" => kind.to_s,
                   "then" => counts["then"].to_i, "else" => counts["else"].to_i,
                   "arms" => arms.map { |(arm, _, l, c), n| { "kind" => arm.to_s, "line" => l, "col" => c, "count" => n } } }
        end
      end
      out
    end

    # Constants whose value is a class named otherwise: `Impl = case ... end` picked at load time.
    MOD_CONSTANTS = Module.instance_method(:constants)
    MOD_AUTOLOAD = Module.instance_method(:autoload?)
    # The constant a qualified name names, or nil: never through a pending autoload, which would load a file the
    # program never did, with this hook watching (decision 404).
    def const_at(name)
      name.to_s.split("::").reject(&:empty?).reduce(Object) do |mod, seg|
        return nil unless mod.is_a?(Module) && MOD_CONST_DEFINED.bind_call(mod, seg, false) && !MOD_AUTOLOAD.bind_call(mod, seg)

        MOD_CONST_GET.bind_call(mod, seg, false)
      end
    rescue StandardError, NameError
      nil
    end

    MOD_NAME = Module.instance_method(:name)
    MOD_ANCESTORS = Module.instance_method(:ancestors)
    MOD_CONST_GET = Module.instance_method(:const_get)
    MOD_CONST_DEFINED = Module.instance_method(:const_defined?)

    def const_classes
      out = {}
      @classes.each_key do |name|
        owner = RugarooBoot.const_at(name)
        next unless Module === owner

        # Module's own methods: a module can make them private for itself (brew's Cask::Quarantine, `extend self`).
        (MOD_CONSTANTS.bind_call(owner, false) | @private_constants[owner]).each do |c|
          next if MOD_AUTOLOAD.bind_call(owner, c)

          v = (MOD_CONST_GET.bind_call(owner, c, false) rescue next)
          next unless Module === v # not v.is_a?: a BasicObject constant (brew's LazyObject) has none

          vn = MOD_NAME.bind_call(v)
          out["#{name}::#{c}"] = vn if vn && vn != "#{name}::#{c}"
        end
      end
      out
    end

    # Each T::Struct's props as MRI ended up with them, for those a load-time loop declared under computed names
    # (Homebrew's FormulaStruct predicates, decision 241): name, Sorbet type text, and a literal default.
    def sorbet_structs
      return {} unless defined?(::T::Struct)

      literal = [NilClass, TrueClass, FalseClass, Integer, Float, String, Symbol]
      out = {}
      ObjectSpace.each_object(Class) do |k|
        next unless k < ::T::Struct && MOD_NAME.bind_call(k)

        props = (k.props rescue next)
        out[MOD_NAME.bind_call(k)] = props.map do |name, rules|
          h = { "name" => name.to_s, "type" => rules[:type_object].to_s }
          if rules.key?(:default)
            d = rules[:default]
            h["default"] = d.inspect if literal.any? { |c| d.is_a?(c) } || ((d.is_a?(Array) || d.is_a?(Hash)) && d.empty?)
          end
          h
        end
      end
      out
    end

    # After the program ran: load each autoload it registered and never touched, so the class bodies in those files run
    # under the hooks (their `class_eval` strings, `const_set`s, aliases). The compiler offers such a file only when
    # compiled code names its constant (decision 444), and it needs what the body evaluated to compile it at all
    # (rubocop's helper mixins define their NodePattern matchers at load). What the program itself loaded is taken
    # first, so the manifest still says which autoloads it resolved.
    def load_unresolved_autoloads(resolved)
      std = [RbConfig::CONFIG["rubylibdir"], RbConfig::CONFIG["archdir"]]
      before = @evals.size
      resolved.each do |a|
        next if a["resolved"] || a["owner"].nil?

        path = a["path"].to_s
        path += ".rb" unless path.end_with?(".rb")
        file = File.absolute_path?(path) ? path : $LOAD_PATH.map { |d| File.join(d.to_s, path) }.find { |f| File.file?(f) }
        next unless file && File.file?(file) && std.none? { |d| file.start_with?("#{d}/") }

        owner = RugarooBoot.const_at(a["owner"])
        next unless owner.is_a?(Module)

        begin
          owner.const_get(a["const"])
        rescue ::Exception # rubocop:disable Lint/RescueException -- a file that cannot load here is simply not offered
          nil
        end
      end
      @evals[before..].each { |e| e["lazy"] = true }
      @lazy_features = $LOADED_FEATURES - @features
    end

    def dump(path)
      autoloads = resolve_autoloads
      loaded_features = $LOADED_FEATURES - @features
      state = class_state
      load_unresolved_autoloads(autoloads)
      @class_tp&.disable
      @eval_tp&.disable
      @line_tp&.disable
      @alias_tp&.disable
      @attr_tp&.disable
      @include_tp&.disable
      classes = @classes.map do |name, info|
        owner = RugarooBoot.const_at(name)
        anc = owner.is_a?(Module) ? owner.ancestors.map { |a| safe_name(a) } : []
        info.merge("ancestors" => anc)
      end
      number_cells
      manifest = {
        "loaded_features" => loaded_features,
        "load_order" => (@lazy_features || loaded_features), # every file in the order its load finished, the lazy phase's last
        "load_path" => $LOAD_PATH.map(&:to_s),
        "std_dirs" => [RbConfig::CONFIG["rubylibdir"], RbConfig::CONFIG["archdir"]], # MRI's own library: a file there is never a source (decision 404)
        "classes" => classes,
        "define_methods" => kept_define_methods,
        "aliases" => @aliases,
        "attrs" => attrs,
        "includes" => @includes,
        "run_classes" => run_classes,
        "evals" => @evals.uniq { |e| [e["source"], e["kind"], e["self"], e["caller"]] },
        "autoloads" => autoloads,
        "class_state" => state,
        "branches" => branches,
        "const_classes" => const_classes,
        "delegators" => @delegators,
        "structs" => sorbet_structs,
        "env_reads" => env_reads,
        "env_order" => @env_order.keys,
      }
      File.write(path, generate(manifest))
    end

    # json loads at dump, from the stdlib dirs first: the program's own `require "json"` resolves as without the hook, and a local json.rb cannot shadow ours.
    def generate(manifest)
      require "rbconfig"
      saved = $LOAD_PATH.dup
      begin
        $LOAD_PATH.unshift(RbConfig::CONFIG["rubylibdir"], RbConfig::CONFIG["archdir"])
        require "json"
      ensure
        $LOAD_PATH.replace(saved)
      end
      JSON.pretty_generate(manifest)
    end
  end
end

# racc's C extension is not compiled (pureFallback, decision 427): its own switch makes boot take the Ruby routines the
# program will, so the class_eval'd `do_parse` names `_racc_do_parse_rb`, not `_racc_do_parse_c`.
Racc_No_Extensions = true
RugarooBoot.install
at_exit { RugarooBoot.dump(ENV["RUGAROO_BOOT_OUT"]) if ENV["RUGAROO_BOOT_OUT"] && $$ == RugarooBoot.pid } # a forked child exits through here too
