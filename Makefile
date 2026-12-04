# Build a static gosearch. Standard library only.

.PHONY: build test fmt vet

build:
	CGO_ENABLED=0 go build -o gosearch .

test:
	go test -race ./...

fmt:
	gofmt -w .

vet:
	go vet ./...
