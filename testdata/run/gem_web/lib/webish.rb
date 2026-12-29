module Webish
  class App
    class << self
      def routes = @routes ||= {}
      def filters = @filters ||= []

      def get(path, &block)
        routes[path] = compile!("GET", path, block)
      end

      def before(&block)
        filters << compile!("BEFORE", "", block)
      end

      def unbound(path) = routes[path]

      private

      def compile!(verb, path, block)
        generate_method("#{verb} #{path}", &block)
      end

      def generate_method(method_name, &block)
        define_method(method_name, &block)
        method = instance_method method_name
        remove_method method_name
        method
      end
    end

    attr_reader :path

    def call(path, *args)
      @path = path
      self.class.filters.each { |f| f.bind(self).call }
      self.class.routes[path].bind(self).call(*args)
    end
  end
end
