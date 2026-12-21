.PHONY: run dev tidy build vet test

run:
	go run ./cmd/server

dev:
	air -c .air.toml

tidy:
	go mod tidy

build:
	go build ./...

vet:
	go vet ./...

test:
	go test ./internal/...
