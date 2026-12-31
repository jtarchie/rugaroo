# String's searches by a pattern only the run knows.
module SigPats
  class G
    PATS = { re: /b+/, s: "b", n: nil }
    def one(n)
      x = PATS[n]
      s = "abbcb"
      r = [s.split(x), s.split(x, 0), s.split(x, -1), s.split(x, 2)]
      r << s.index(x, 2) << s.index(x) << s.rindex(x) << s.rindex(x, 1) << s.partition(x) << s.rpartition(x) << s.sub(x, "-") << s.gsub(x, "-") << s.scan(x) << s.start_with?(x) << s[x] << s.slice(x) if x
      r << s.sub(x) { |m| m.upcase } << s.gsub(x) { |m| m.upcase } if x
      r << s.include?(x.to_s) if x
      r
    end
  end
end
