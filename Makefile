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
# go:generate lines in main.go). Needs terraform on PATH, or tfplugindocs
# downloads one.
generate:
	go generate ./...

.PHONY: default build install test vet lint generate
