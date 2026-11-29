# Sibling subclasses of a base that never names @builder own one field each (Racc::Parser's Parser::Base and NodePattern::Parser).
class Ivarbase
  def label = self.class.name
end

class Ivarbld
  def wrap(text)
    "<#{text.upcase}>"
  end
end

class Ivarown < Ivarbase
  def initialize(builder = Ivarbld.new)
    @builder = builder
  end

  def run(text) = @builder.wrap(text)
end

class Ivarother < Ivarbase
  Builder = Ivarbld

  def initialize(builder = self.class::Builder.new)
    @builder = builder
  end

  def run(text) = @builder.wrap(text.to_s)
end
