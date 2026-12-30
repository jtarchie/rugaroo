# load_path: lib
# TestBootRandom builds this once and runs it twice: a `new` line must differ between the runs, a `same` line must not,
# and an `unset` one is a value rugaroo cannot compute at start, which must raise (decision 626).
require "random_state"

class RandomApp < RandomBase
  setting :own, SecureRandom.hex
end

class RandomSite < RandomSettings
end

def unset
  yield
rescue NotImplementedError
  "raised"
end

kid = RandomKid.new
puts "new const #{RandomState::CONST}"
puts "new derived const #{RandomState::DERIVED}"
puts "new const_set #{RandomState::TOKEN}"
puts "new ivar #{RandomState.ivar}"
puts "new cvar #{RandomState.cvar}"
puts "new memo #{RandomState.memo}"
puts "new define_singleton_method #{RandomState.secret}"
puts "new derived setting #{RandomState.derived}"
puts "new define_method #{RandomBase.new.key}"
puts "new define_method of a subclass #{kid.key}"
puts "new in an Array #{kid.list[1]}"
puts "new in a Hash #{kid.table[:key]}"
puts "new Integer #{kid.number}"
puts "new shuffle #{kid.order}"
puts "new pid #{kid.pid}"
puts "new time #{kid.now}"
puts "new singleton_class.define_method #{RandomKid.class_key}"
puts "new send(:define_method) #{kid.sent_key}"
puts "new shared local #{kid.current}"
kid.roll
puts "new shared local, changed #{kid.current}"
puts "new class-body local #{kid.body}"
puts "new loop local #{kid.each_one}"
puts "new user class #{RandomApp.new.own}"
puts "new setting #{RandomSettings.session_secret}"
puts "new evaluated setting #{RandomSettings.number}"
puts "same year #{kid.year == Time.now.year} #{kid.today == Date.today.to_s}"
puts "same inherited setting #{RandomSite.session_secret == RandomSettings.session_secret}"
puts "same branch #{RandomKid.branch == (ENV["RUGAROO_BOOT_CHECK"] ? "one arm" : "the other")}"
puts "same each its own #{kid.each_one == kid.each_two} #{kid.key == RandomBase.new.key}"
puts "same fixed #{kid.fixed} #{RandomState.fixed} #{kid.passed_fixed}"
puts "unset passed block #{unset { kid.passed_key }}"
puts "unset class_eval #{unset { kid.evaluated }}"
