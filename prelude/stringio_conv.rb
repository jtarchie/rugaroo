# rbs_inline: enabled

require_relative "stringio"

# implicit_conv.rb's puts for a program that also loads stringio.
class StringIO < Object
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
