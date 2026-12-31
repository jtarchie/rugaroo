# gsub! with a block: nil when nothing matched, the String when a match is its own replacement (decision 172).
word = "abc".dup
p word.gsub!(/[a-c]/) { |m| m }
p word.gsub!(/x/) { |m| m }
p word.sub!("b") { "b" }
p word.sub!(/b/) { "B" }
