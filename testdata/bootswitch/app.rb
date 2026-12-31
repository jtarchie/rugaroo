# load_path: lib
# TestBootEnvSwitch builds and runs this with FAKE_DEBUG set and not (decision 628).
require "switchlib"

def try
  yield
rescue ArgumentError, NotImplementedError => e
  e.class
end

app = SwitchBase.new
puts app.on_send(1), app.on_str(2)
puts try { app.on_send(9) }
puts "-- not computed at start"
puts try { app.key }, try { app.mode }
