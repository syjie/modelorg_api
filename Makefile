.PHONY: run tidy build vet test

run:
	go run ./cmd/server

tidy:
	go mod tidy

build:
	go build ./...

vet:
	go vet ./...

test:
	go test ./internal/...
