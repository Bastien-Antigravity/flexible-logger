VERSION := $(strip $(shell cat VERSION.txt))
$(if $(VERSION),,$(error VERSION.txt is missing or empty))

.PHONY: all build test verify-standalone version clean

all: build

version:
	@echo $(VERSION)

verify-standalone:
	@echo "Verifying standalone Go build & race tests (GOWORK=off)..."
	GOWORK=off go build ./...
	GOWORK=off go test -race ./...

build:
	@echo "Building repository (version $(VERSION))..."
	@if [ -f "go.mod" ]; then go build ./...; fi

test:
	@echo "Running race tests (version $(VERSION))..."
	@if [ -f "go.mod" ]; then go test -v -race ./...; fi

clean:
	@echo "Cleaning build artifacts..."
	@rm -rf dist build bin/ logs/ *.egg-info target/
