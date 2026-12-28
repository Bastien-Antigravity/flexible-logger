VERSION := $(strip $(shell cat VERSION.txt))
$(if $(VERSION),,$(error VERSION.txt is missing or empty))

.PHONY: all build test bench verify-standalone version clean

all: build

version:
	@echo $(VERSION)

verify-standalone:
	@echo "Verifying standalone Go build, vet & race tests (GOWORK=off)..."
	GOWORK=off go vet ./...
	GOWORK=off go build ./...
	GOWORK=off go test -race -count=1 ./...

build:
	@echo "Building flexible-logger (version $(VERSION))..."
	go build ./...

test:
	@echo "Running race tests (version $(VERSION))..."
	go test -v -race -count=1 ./...

bench:
	@echo "Running hot-path benchmarks (-benchmem, version $(VERSION))..."
	go test -run=^$$ -bench=. -benchmem ./src/engine ./src/serializers ./tests

clean:
	@echo "Cleaning local build and log artifacts..."
	@rm -rf dist build bin/ logs/
