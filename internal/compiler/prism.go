package compiler

// prismVersion is the release of go-ruby-prism (the compiler's parser), prelude/go/prismwasm.go (the same prism.wasm), vendored/prism and prelude/prism.rb, which must match: serialize.rb rejects other versions' bytes (decisions 427, 513, 514).
const prismVersion = "2.1.0"
