# opentalon-cli — build, test, lint.

.PHONY: build test lint

BINARY_NAME ?= opentalon-cli

build:
	go build -o $(BINARY_NAME) .
	@echo "Built: $(BINARY_NAME)"

test:
	go test -race -count=1 ./...

lint:
	golangci-lint run
