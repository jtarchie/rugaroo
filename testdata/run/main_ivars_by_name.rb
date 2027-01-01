# main's ivars asked for by name, and a def of the class's own name that is not main's (decision 667). Alone: instance_variables lists them all.
require "json"
@conf = {} #: Hash[String, Integer]
@list = [] #: Array[String]
def conf = @conf
def list = @list

def set(k, v)
  @conf[k] = v
  list << k
  log("set #{k}")
end

def log(m) = puts("[log] #{m} #{conf.size}")

class Job
  def run = log("job")
  def log(m) = puts("job's own #{m}")
end
set("a", 1)
set("b", 2)
Job.new.run
p conf, @list.map(&:upcase), @conf.sum { |_, v| v }
%w[x y].each { |k| set(k, k.size) }
puts JSON.generate(conf)
if @conf.key?("a") then puts "has a" end
m = method(:set)
m.call("z", 9)
p conf.size
send(:set, "q", 1)
p @conf["q"]
p instance_variables.sort, instance_variable_get(:@list).size
instance_variable_set(:@zap, 3)
p @zap
p defined?(@conf), defined?(@zork), defined?(@never)
def boom = raise(ArgumentError, "no #{@conf.size}")
begin
  boom
rescue => e
  puts e.message, e.backtrace.first[/in .*/]
end
