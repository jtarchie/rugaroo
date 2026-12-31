# A pattern only the run knows: a String or a Regexp.
module SigSplit
  class G
    SEPS = { ";" => /; */, "x" => "x" }
    def cut(s, sep) = s.split(sep ? SEPS[sep] : /& */, 3)
  end
end
