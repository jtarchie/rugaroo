s = +"abc"
t = s
n = 0
s.each_char { |c| t << c if (n += 1) < 3 }
p s
