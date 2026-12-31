# A Hash subclass declared with type parameters.
module SigHashsub
  class G < Hash
    def [](k) = super(k.downcase)
    def []=(k, v)
      super(k.downcase, v)
    end
  end
end
