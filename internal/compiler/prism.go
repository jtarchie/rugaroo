package compiler

// prismVersion is the release of prelude/go/prismwasm.go, vendored/prism and prelude/prism.rb, which must match: serialize.rb rejects other versions' bytes (decisions 427, 513). The compiler's own parser, go-ruby-prism, is a separate release.
const prismVersion = "2.1.0"
