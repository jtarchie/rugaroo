GJ_LAYOUT = { page: { width: 80 } }.freeze

module GjPage
  def self.render(title = nil, ink:, layout: GJ_LAYOUT)
    all = layout.dup
    all = all.merge(title: title) if ink == "black"
    yield all if block_given?
    all
  end
end

class GjStamp
  def render(mark, **rest) = [mark, rest]
end

class GjPrinter
  attr_reader :job

  def initialize
    @job = lambda do |title, notes, ink|
      GjPage.render(title.to_s, ink: ink, layout: GJ_LAYOUT.merge(notes: notes))
    end
  end

  def pass_on(target, opts)
    target.render("z", **opts)
  end
end
