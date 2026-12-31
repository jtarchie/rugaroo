# gem: gem_sigs/lib
# load_path: gem_sigs/lib
# A block a gem runs with instance_eval: only the gem's signature says which self and value it gets (decision 653).
require "sig_gendyn"
p SigGendyn::Builder.new { run 1 }.ran, SigGendyn::Builder.new { |b| b.run 2 }.ran
