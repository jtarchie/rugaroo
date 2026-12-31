# ruby: ^Enumerable$
# rugaroo: Array
# when: \.(slice_when|chunk_while|slice_before|slice_after)\b
# why: decision 58: slice_when and its kin answer an Array, not an Enumerator
r = [1, 2].slice_when { |a, b| a < b }
puts r.is_a?(Array) ? "Array" : "Enumerable"
