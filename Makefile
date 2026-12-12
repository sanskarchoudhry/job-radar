.PHONY: test build run

test:
	go test -race -v ./...

build:
	go build -o job-radar ./cmd/radar

run: build
	./job-radar
