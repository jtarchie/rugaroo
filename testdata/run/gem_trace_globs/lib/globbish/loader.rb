# rubocop's FeatureLoader: a require of a name held untyped, and a LoadError that carries what it could not load.
class Globbish::Loader
  def initialize(feature)
    @feature = feature
  end

  def self.untyped(file) = require(file)

  def load
    require(target)
  rescue ::LoadError => e
    raise if e.path != target

    begin
      require(namespaced)
    rescue ::LoadError => e2
      raise LoadError, e if e2.path == namespaced

      raise e2
    end
  end

  private

  def target = @feature.start_with?(".") ? "./x/#{@feature}" : @feature
  def namespaced = @feature.tr("-", "/")
end
