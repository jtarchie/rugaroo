Dir[File.expand_path("../versions/*.rb", __FILE__)].sort.each { |f| require_relative f }
%w[single].each { |k| require_relative "../globbish/other/#{k}" }
