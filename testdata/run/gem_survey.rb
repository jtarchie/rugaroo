# gem: gem_survey
# load_path: gem_survey
require "stringio"
require "tempfile"
require "zlib"
require "survey"
c = Survey::Cfg.new
p c.d, c.init?
c.set([1])
p c.d, c.init?
p Survey::Dec.new.go("ab-c"), Survey::Dec.new.go("q")

p SurveyDiff::Lcs.lcs([1, 2, 3], [2, 3]), SurveyDiff::Lcs.size2([1, 2])
p Survey::Cb.new.cbs
h = Survey::Hs.new
h[:a] = 1
p h["a"], h.size
p StringIO.new.tty?, StringIO.new.isatty

Tempfile.create("survey") do |f|
  f.write("01020304")
  f.flush
  p Survey::Rd.new.one(f.path)
end
puts Survey::Shown.new
puts "#{Survey::Shown.new}"
p Survey::Fs.new("a%a%b").go("a"), Survey::Fs.new("a%b").dd
p Survey::Maker.new.same([1]), Survey::Maker.new.same("s"), Survey::Maker.new.same({ a: 1 })

p Survey::Nk.new.norm("a.1.true", "."), Survey::Nk.new.norm([:x, "y.z"], ".")
p Survey::Tk.new.find(10, 12)
p Survey::Run.new.go([Survey::Sub1.new, Survey::Sub2.new]), Survey::Run.new.go([Survey::Sub2.new])

p Survey::Ps.new.dec2("a.b.com"), Survey::Ps.new.dec("zz")
p Survey::Nn.new.go("q.com"), Survey::Nn.new.dec("zz")
puts Survey::Os.new
[Survey::Os.new, 1].each { |x| puts x }

p Survey::Ec.new.ok
begin
  Survey::Ec.new.a("x", "y")
rescue NameError => e
  puts e.message
end

p Survey::Wl.new.app("a.b")
p Survey::Wl.new.mp("a.true")
p Survey::Wl.new.mp2("a.true")

l = Survey::Lk.new
l.add(:en, :hi)
p l.look([:en, :hi, :one]), l.look([:en, :hi, :one, :z]), l.look2([:en, :hi, :one])

pair = SurveyDiff::Pair.load
p pair, SurveyDiff::Pair.two.left

p Survey::Bf.new("a\nb\n").ls, Survey::Bf.new("a\nbc").sizes
