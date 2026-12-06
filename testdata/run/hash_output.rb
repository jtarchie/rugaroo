# rbs_inline: enabled

# Checks whose subject is puts/p formatting of hashes; the rest moved to testdata/test/hash_test.rb.

# puts takes a braceless hash (was hash_args.rb)
puts(a: 1)
puts 1, b: 2

# print and puts of hashes and arrays of hashes (was hash_inspect.rb)
h = { "b" => 20, "c" => 30 } #: Hash[String, Integer]
e = {} #: Hash[String, Integer]
print h, "\n"
print e, "|", { a: 1 }, "\n"
puts [h, [{ b: 2 }]]
print [h], "\n"
puts [e]

# transform_keys! (#226): a mapping Hash or a block, in place; replace/update on an empty {} as the issue's repro
tk_e = {}
p((0; tk_e).replace({ 1 => 2 }))
tk_k = {}
tk_x = tk_k
tk_x = nil if ARGV.size > 99
p tk_x.update({ 5 => 6 })
p tk_x.replace({ 5 => 6 })
tkh = { a: 1, b: 2 }
(0; tkh).transform_keys!({ a: :A, b: :B })
p tkh
p({ a: 1, b: 2 }.transform_keys!({ a: :b, b: :a }))
p({ a: 1, b: 2, c: 3 }.transform_keys! { |k| k == :a ? :c : k })
p({ a: 1, b: 2 }.transform_keys({ a: :A }))
