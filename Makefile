default: build

build:
	go build -o terraform-provider-yoto .

install:
	go install .

test:
	go test ./...

vet:
	go vet ./...
	gofmt -l . | (! grep .)

lint:
	golangci-lint run

# Regenerates docs/ from the schema, templates/ and examples/ (see the
# go:generate lines in tools/tools.go). tfplugindocs lives in its own module
# under tools/, so its dependencies stay out of the provider's go.mod. Needs
# terraform on PATH, or tfplugindocs downloads one.
generate:
	cd tools && go generate ./...

.PHONY: default build install test vet lint generate
