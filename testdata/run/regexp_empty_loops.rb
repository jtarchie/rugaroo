# A repeated group that can match nothing ends at its first empty turn, before its other branches are tried (decision 670).

p "foo bar"[/(?:\w*|\s)*/]
p "aaabbb"[/(?:a*|b)+/], "aaabbb"[/(?:a|(?=b)|b)*/], "ab"[/(?:|a|b)*/]
p "aaabbb".match(/(a|b|())*/).to_a
p "aaa".match(/(a*)*/).to_a, "aab".match(/(a+|)+b/).to_a, "aaa".match(/(|a)*/).to_a
p "a,b,,c".scan(/(?:[a-z]*|,)+/), "aXbX".gsub(/(?:[a-z]*?|X)+X/, "-"), "x  y".split(/(?:\s?|y)*\s/)

# The pattern known only when it runs
src = ARGV.empty? ? "(?:a*|b)*" : "a"
p "aaabbb"[Regexp.new(src)], "aaabbb"[/#{src}$/]

# Nothing but nothing left to match: RE2 and Ruby agree
p "aabb"[/(?:a?b?)*/], "foo bar"[/(?:\w|\s*)*/], "aab" =~ /(?:a*)*b/
