# ruby: (^|[\[{ ])(-?\d+)([,}\]]|$)
# rugaroo: $1$2.0$3
# when: \d\.\d
# why: decision 12: a container of Floats holds an Integer literal as a Float
r = Set[1.5, 2]
p r
