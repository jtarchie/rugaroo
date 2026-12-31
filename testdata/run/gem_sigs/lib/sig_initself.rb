# An initialize whose block takes self, and a subclass whose super passes the block on.
module SigInitself
  class Resp
    attr_accessor :status
    def initialize(status = 200)
      @status = status
      yield self if block_given?
    end
  end
  class Sub < Resp
    def initialize(*)
      super
      @status += 1
    end
    def extra = "sub#{status}"
  end
  class Plain < Resp
  end
  class App
    def go = [Resp.new(3) { |r| r.status = 5 }.status, Sub.new.extra, Sub.new(4) { |r| r.status = 9 }.extra, Plain.new.status]
  end
end
