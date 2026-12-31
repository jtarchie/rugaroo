# ruby: \bfalse\b
# rugaroo: true
# when: = (Str\.new\()?"[^"]*"\)?(\.freeze)?\n
# why: decision 221: a String asked when the program runs counts as frozen when it has a literal's bytes
r = "a"
p r.frozen?
