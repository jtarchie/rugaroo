# values_at given a list of unknown elements: a Hash's is one method, a list's takes a Range too (decision 642).
module SolvePicks
  NAMES = Hash.new do |hash, key|
    hash[key] = key.to_s if key.is_a?(Symbol)
  end

  def self.names(detected) = NAMES.values_at(*detected)
  def self.of_hash(hash, keys) = hash.values_at(*keys)
  def self.of_list(list, at) = list.values_at(*at)
end
