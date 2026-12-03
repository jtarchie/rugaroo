# clone on an instance from `new` on a Class value calls initialize_clone (#208, decision 554)
class CloneDoc
  attr_reader :log

  def initialize_clone(o, freeze: nil) = (@log = ["clone"])
end
p [CloneDoc, 1][0].new.clone.log
