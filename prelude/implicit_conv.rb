# rbs_inline: enabled

# puts asks an object for to_ary before to_s, as MRI's does (decision 420). Loaded when a file defines one; without it no
# object answers.
class String < Object
  # What puts prints of a: an Array, whose elements it prints, or a's text.
  #: (untyped) -> untyped
  def self.__puts_as(a) = %x{
    v := rbUnbox(a)
    if _, ok := v.(Array_Any); ok {
      return v
    }
    if xs, ok := rbCheckAry(v); ok {
      return xs
    }
    return rbToS(a)
  }
end

module Kernel
  private

  #: (*untyped) -> nil
  def puts(*args)
    if args.empty?
      __write("\n")
      return nil
    end
    args.each do |a|
      v = a.nil? ? "" : String.__puts_as(a) #: untyped
      if v.is_a?(Array)
        v.each { |e| puts(e) }
      else
        s = v.to_s
        __write(s.end_with?("\n") ? s : s + "\n")
      end
    end
    nil
  end
end

module IOWritable
  #: (*untyped) -> nil
  def puts(*args)
    if args.empty?
      write("\n")
      return nil
    end
    args.each do |a|
      v = a.nil? ? "" : String.__puts_as(a) #: untyped
      if v.is_a?(Array)
        v.each { |e| puts(e) }
      else
        s = v.to_s
        write(s.end_with?("\n") ? s : s + "\n")
      end
    end
    nil
  end
end
