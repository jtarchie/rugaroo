# load_path: lib
# TestBootEnv builds this under one environment and runs it under others: each line but the last ones must be what Ruby
# prints there (decision 628).
require "envlib"

class EnvApp < EnvBase
  setting :own, ENV.fetch("FAKE_KEY", "unset")
end

def unset
  yield
rescue NotImplementedError
  "raised"
end

app = EnvApp.new
puts "const #{EnvState::CONST} #{EnvState::DERIVED} #{EnvState::TOKEN} #{EnvState::SWITCH}"
puts "fetch with a block #{EnvState::BLOCK} #{EnvState::BLOCK_KEY}"
puts "case #{EnvState::LEVEL} #{EnvState::LOW}"
[-> { EnvState::HIGH }, -> { EnvState::ONLY_ELSE }].each do |read|
  puts "case, one arm #{read.call.inspect}"
rescue NameError => e
  puts e.message
end
puts "ivar #{EnvState.ivar.inspect}"
puts "define_method #{app.key}"
puts "derived #{app.derived}"
puts "digest #{app.digest}"
puts "Hash #{app.table[:key].inspect} #{app.table[:fixed]}"
puts "Array #{app.list[1].inspect}"
puts "values_at #{app.all.inspect}"
puts "select #{app.prefixed.inspect}"
puts "nil or a String #{app.maybe.inspect}"
puts "Integer #{app.count + 1}"
puts "comparison #{app.switch} #{app.mode} #{app.given}"
puts "fixed #{app.fixed}"
puts "define_singleton #{EnvApp.class_key}"
puts "through a local #{app.local}"
puts "through a constant #{app.from_const}"
puts "user class #{app.own}"
puts "branch #{EnvBase.branch} #{EnvBase.through_local}"
puts "Sinatra's set #{EnvSettings.api_key} #{EnvSettings.environment.inspect} #{EnvSettings.port}"
puts "host and user #{app.host == Socket.gethostname} #{app.login == Etc.getlogin}"
puts "-- not computed at start"
puts "passed block #{unset { app.passed_key }}"
puts "class_eval #{unset { app.evaluated }}"
puts "passed comparison #{app.passed_mode}"
puts "declared #{app.declared}"
