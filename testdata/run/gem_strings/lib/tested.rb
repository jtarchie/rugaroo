# A gem's untyped value found to be a String is read as one, and still changed in place (decision 643).
module Tested
  def self.look(x)
    case x
    when String
      return "empty" if x.empty?

      x << "+" if x.start_with?("a")
      [x.size, x[0], x.upcase, x.split("b"), x]
    when Symbol then x.to_s
    end
  end

  def self.guard(x)
    return "not" unless x.is_a?(String)

    before = x.length
    x.sub!("a", "AA")
    [before, x.length, x.index("A"), x.include?("AA")]
  end

  def self.both(x) = x.is_a?(String) && x.end_with?("z") ? x.chomp("z") : x

  def self.reassigned(x)
    if x.is_a?(String)
      y = x.strip
      x = x.length
      [x + 1, y]
    end
  end

  class Holder
    def initialize(v) = @v = v

    def show
      if @v.is_a?(String)
        @v << "!"
        [@v.size, @v.reverse]
      else
        @v
      end
    end
  end

  def self.fresh = String.new("abc")
  def self.run = [look(fresh), look("".dup), look(:s), look(nil), guard(fresh), guard(4), both(fresh << "z"), both(3), reassigned(fresh), Holder.new(fresh).show, Holder.new(7).show]
end
