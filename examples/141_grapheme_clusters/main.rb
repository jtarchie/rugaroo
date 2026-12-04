# String#grapheme_clusters splits text into what a reader sees as one character.
samples = {
  "accent" => "éa",
  "family" => "\u{1F468}‍\u{1F469}‍\u{1F467}x",
  "flags" => "\u{1F1EF}\u{1F1F5}\u{1F1FA}\u{1F1F8}",
  "hangul" => "각",
  "crlf" => "a\r\nb"
}
samples.each do |name, text|
  puts "#{name}: #{text.grapheme_clusters.inspect} (#{text.length} chars)"
end
"aé".each_grapheme_cluster { |g| puts g.length }
