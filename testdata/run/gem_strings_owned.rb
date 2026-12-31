# gem: gem_strings/lib
# load_path: gem_strings/lib
require "owned"
require "tested"
p Owned.plain(%w[a b]), Owned.kept, Owned.early(%w[a b stop c]), Owned.early(%w[a])
p Owned.last_use({}), Owned.held_then_edited, Owned.held_in_loop, Owned.new_each_turn
p Owned.set_some_turns, Owned.two_holders, Owned.codepoint(233), Owned.edits
[nil, :a, 1.5].each { |v| begin; p Owned.wrong(v); rescue TypeError => e; puts "TypeError"; end }
p Owned.later, Owned.ensured, Owned.passed, Owned.read_by_call, Owned.dupped
p Owned.maybe(true), Owned.maybe(false), Owned.nil_first(true), Owned.nil_first(false)
p Owned.block_value, Owned.or_value(nil), Owned.or_value("k"), Owned.unicode
Tested.run.each { |x| p x }
shared = +"abc"
p Tested.look(shared), shared
