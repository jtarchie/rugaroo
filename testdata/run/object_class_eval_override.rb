# A class's own `def self.class_eval` answers `Const.class_eval { ... }`: the block is not run as its body (decision NNN).
class CevOverride
  def self.class_eval = 42
  def x = 1
end
p(CevOverride.class_eval { def x = 2 })
CevOverride.class_eval { def x = 3 }
p CevOverride.new.x
