# frozen_string_literal: true

source "https://rubygems.org"

# Type annotations: `rbs-inline` extracts `#:` comments, `rbs` validates them.
gem "rbs", "~> 4.0"
gem "rbs-inline", "~> 0.14", require: false

# The HTTP server examples run on under MRI (stdlib until Ruby 3.0). The
# transpiler maps it, and net/http's client, onto Go's net/http.
gem "webrick", "~> 1.9"

# Gems rugaroo compiles unmodified (#82): rack 3.2.7 is what sig/gems/rack was written against.
gem "cuba", "~> 4.0"
gem "sinatra", "~> 4.2"
gem "roda", "~> 3.111"
gem "rack", "~> 3.2", ">= 3.2.7"

# Serves a Rack app on WEBrick under MRI; the transpiler maps it onto Go's net/http too.
gem "rackup", "~> 2.3"

# Sorbet-typed programs (#95): MRI runs them with the real runtime; rugaroo reads `sig {}` as types.
gem "sorbet-runtime", "~> 0.6"

# A pure-Ruby priority queue rugaroo compiles unmodified (example 120).
gem "pairing_heap", "~> 3.1"

# Type inference without annotations (dev tool, not a test dependency): `bundle exec tyda file.rb`
# prints inferred RBS. See CLAUDE.md for when to reach for it.
gem "tyda", require: false, group: :development

# Redis client under Sidekiq (example 144).
gem "redis-client", "0.31.0"

# Background jobs (example 146).
gem "sidekiq", "8.1.8"

# HTTP client (example 149): rugaroo compiles the unmodified gem from a traced run.
gem "faraday", "2.16.0"

# Markdown to HTML (example 123): rugaroo compiles the unmodified gem from a traced run (decision 330).
gem "kramdown", "~> 2.5"

# Templates (example 124): Jekyll 4's liquid, compiled unmodified from a traced run.
gem "bigdecimal", "4.0.1" # liquid 4 requires it; what Ruby 4.0.10 bundles (decision 481); a bundled gem since Ruby 3.4, so Bundler must list it
gem "liquid", "~> 4.0"

# SQLite under MRI for example 122; rugaroo maps `require "sqlite3"` onto its own Fiddle port of this gem (decision 327).
gem "sqlite3", "~> 2.10"

# C calls under MRI for example 127; rugaroo maps `require "ffi"` onto its own port over Fiddle (decision 375).
gem "ffi", "~> 1.17"

# MRI's side of the prism oracle (prism_test, example 136) at the release rugaroo bundles in vendored/prism (decision 427).
gem "prism", "2.1.0"

# MRI's oracle runs on this bundle (testdata/mri_gems.rb, decision 481): non-default gems tests require, at the measured version.
gem "abbrev", "0.1.2"
gem "benchmark", "0.5.0"
gem "csv", "3.3.5"
gem "fiddle", "1.1.8"
gem "json", "2.21.1" # newer than Ruby 4.0.10's default 2.18.3: json_test and rxjson_test pin 2.19+ behaviour
gem "minitest", "6.1.0"
gem "observer", "0.1.2"
gem "ostruct", "0.6.3"
gem "racc", "1.8.1" # TestTraceRacc runs a racc-generated parser

# example 150: the parser gem
gem "parser", "3.3.14.0"

# Bundled gems ruby/spec's library/ directories exercise (decision 409): pinned to what Ruby 4.0.10 (.mri-version, decision 413) bundles, so the spec
# numbers in docs/support.md name one version. rugaroo compiles them unmodified, as installed gems.
gem "drb", "~> 2.2.3"
gem "getoptlong", "~> 0.2.1"
gem "matrix", "~> 0.4.3"
gem "mutex_m", "~> 0.3.0"
gem "net-ftp", "~> 0.3.9"
gem "net-imap", "~> 0.6.4"
gem "net-pop", "~> 0.1.2"
gem "net-smtp", "~> 0.5.1"
gem "prime", "~> 0.1.4"
gem "pstore", "~> 0.2.1"
gem "resolv-replace", "~> 0.1.1"
gem "rinda", "~> 0.2.0"
gem "rss", "~> 0.3.2"
