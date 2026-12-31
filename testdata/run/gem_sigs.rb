# gem: gem_sigs/lib
# load_path: gem_sigs/lib
# What a gem's own signatures may say that its code does not (decision 648): each file is one shape from rack's or
# sidekiq's community signatures.
require "sig_const"
require "sig_generic"
require "sig_hashsub"
require "sig_iface"
require "sig_proctype"
require "sig_setter"
require "sig_store"
require "sig_fwd"
require "sig_split"
require "sig_pats"
require "sig_hdr"
require "sig_initself"
require "sig_dynfwd"
require "sig_defname"
require "sig_gendyn"
require "sig_voids"

# const
p SigConst::G.split("a& b"), SigConst::G::LIST

# generic
generic_g = SigGeneric::G.new
p generic_g.redis { |c| c + 1 }
p generic_g.redis { |c| c.to_s }

# hashsub
hashsub_g = SigHashsub::G.new
hashsub_g["A"] = 1
p hashsub_g["a"], hashsub_g

# iface
class SigApp
  def call(env) = [200, env["p"].to_s]
end
p SigIface::G.new(SigApp.new).call({ "p" => 1 })
p SigIface::G.new(->(env) { [201, "l"] }).call({})

# proctype
p SigProctype::G.new(->(x) { x * 2 }).run(4)
p SigProctype::G.new { |x| x.to_s }.run(5)

# setter
setter_g = SigSetter::G.new
p setter_g.size
setter_g.size = 4
p setter_g.grow, setter_g.size

# store
SigStore::G.on_boot { puts "a" }
SigStore::G.on_boot { puts "b" }
SigStore::G.boot

# fwd
p SigFwd::C.new(SigFwd::A.new).redis { |x| x + 1 }
p SigFwd::C.new(SigFwd::B.new).redis { |x| [x] }

# split
split_g = SigSplit::G.new
p split_g.cut("a& b", nil), split_g.cut("a; b", ";"), split_g.cut("axb", "x")

# pats
p SigPats::G.new.one(:re)
p SigPats::G.new.one(:s)
p SigPats::G.new.one(:n)

# hdr
hdr_r = SigHdr::Resp.new
hdr_r.headers["X"] = "z"
hdr_r.headers["l"] = 3
p hdr_r.headers["X"], hdr_r.headers, SigHdr::Resp::DEFAULT

# initself
p SigInitself::App.new.go, SigInitself::Resp.new(1) { |r| r.status = 7 }.status, SigInitself::Sub.new(1) { |r| r.status = 7 }.status

# dynfwd
p SigDynfwd.redis { |c| c.ping }
p SigDynfwd.redis { |c| c.ping.size }

# defname
p SigDefname::Token.new.default_options, SigDefname::Token.new.default_reaction
p SigDefname::Client.new.nodes.map(&:id)

# gendyn
gendyn_r = SigGendyn::Request.new({})
p SigGendyn.touch(gendyn_r), gendyn_r.get_header("a"), gendyn_r.set_header("b", "x")
p SigGendyn.put(SigGendyn::Box.new, :s), SigGendyn.put(SigGendyn::Box.new, 2.5), SigGendyn::Box.wrap(3)

# voids: what a `void` method answers, where the program or the gem reads it (decision 630)
voids = SigVoids.new
p voids.save(4), voids.run(4), voids.twice { |x| x + 5 }, voids.total(2)
p SigVoids.each(3) { |x| x * 10 }, voids.each(3) { |x| x * 10 }, voids.each(3).class
voids_any = [SigVoids.new, 1].first #: untyped
p voids_any.save(4), voids_any.run(4)
voids_seen = []
voids.each(2) { |x| voids_seen << x }
voids.twice { |x| voids_seen << x }
p voids_seen
