# trace: a traced compile takes rugaroo's own copy of the gem files it replaces (decisions 608, 622)
# load_path: gem_trace_sidekiq/lib
require "sidekiq"
require "traced_job"

p TracedJob.get_sidekiq_options.sort
puts Sidekiq::RedisClientAdapter::CompatClient
TracedJob.new.perform("trace")
