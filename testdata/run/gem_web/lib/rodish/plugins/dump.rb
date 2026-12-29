# frozen-string-literal: true

require "shellwords"

module Rodish
  module Plugins
    module Dump
      def self.configure(app, words = nil)
        app.opts[:words] = Shellwords.split(words || "none given")
        app.opts[:up] = :upcase.to_proc
      end

      module Req
        private

        def unsupported(value)
          return "dump #{scope.size}" if value.is_a?(Array)

          super
        end
      end
    end

    register(:dump, Dump)
  end
end
