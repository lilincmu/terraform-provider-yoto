//go:build generate

// Package tools holds the documentation tooling in its own module, so that
// tfplugindocs and its dependencies stay out of the provider's go.mod.
// Run it with `make generate`.
package tools

// Format the examples and regenerate docs/ from the schema, templates/ and
// examples/.
//go:generate terraform fmt -recursive ../examples/
//go:generate go tool tfplugindocs generate --provider-dir .. --provider-name yoto
