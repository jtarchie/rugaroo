# frozen_string_literal: true

# Sequel's Dataset#clone merges a Hash whose value may be nil into its untyped options.
module Mergish
  class Ds
    attr_reader :opts

    def initialize(opts) = @opts = opts

    def clone(opts = nil || (return self))
      c = super(freeze: false)
      c.opts.merge!(opts)
      c
    end

    def from(*source, &block)
      n = 0
      source.map! { |s| s.is_a?(Symbol) ? s : (n += 1; s.to_s) }
      o = { :from => source.empty? ? nil : source.freeze }
      o[:with] = (opts[:with] || []) + [1] if n > 5
      o[:num] = n if n > 0
      clone(o)
    end

    def plain(*source)
      o = { from: source.empty? ? nil : source }
      clone(o)
    end

    def sql
      s = String.new
      list(s, @opts[:from])
      s
    end

    def list(sql, args)
      raise "none" if args.nil? || args == []

      args.each { |a| sql << a.to_s << ";" }
    end
  end
end
