.PHONY: vet test test-go test-capi test-examples release-check release-check-strict check-manifest charts bench build-cli build-lib build-wasm build-wasm-thin build-wasm-core

GO ?= $(shell which go 2>/dev/null || echo $(HOME)/.local/bin/go)
UNAME_S := $(shell uname -s)
ifeq ($(UNAME_S),Darwin)
  SHLIB := python/ruspell/libruspell.dylib
  RPATH_FLAG := -Wl,-rpath,@executable_path/../python/ruspell
else
  SHLIB := python/ruspell/libruspell.so
  RPATH_FLAG := -Wl,-rpath,'$$ORIGIN/../python/ruspell'
endif

build-cli:
	$(GO) build -trimpath -buildvcs=false -ldflags="-s -w" -o bin/ruspell ./cmd/ruspell

build-lib:
	mkdir -p python/ruspell
	$(GO) build -trimpath -buildvcs=false -buildmode=c-shared -ldflags="-s -w" -o $(SHLIB) ./capi
	rm -f $(basename $(SHLIB)).h

test-capi: build-lib
	mkdir -p bin
	cc -Wall -Wextra -Werror -pthread tests/capi_consumer_test.c -I capi -L python/ruspell -lruspell $(RPATH_FLAG) -o bin/capi_consumer_test
	./bin/capi_consumer_test model

build-wasm-thin:
	mkdir -p bin
	GOOS=js GOARCH=wasm $(GO) build -trimpath -buildvcs=false -tags wasm_thin -ldflags="-s -w" -o bin/ruspell-thin.wasm ./cmd/ruspell-wasm

build-wasm-core:
	mkdir -p bin
	GOOS=js GOARCH=wasm $(GO) build -trimpath -buildvcs=false -ldflags="-s -w" -o bin/ruspell-core.wasm ./cmd/ruspell-wasm

build-wasm: build-wasm-thin build-wasm-core

vet:
	$(GO) vet ./...

test-go: vet
	$(GO) test -count=1 -v -race ./...

test-examples: build-lib
	python3 -m unittest discover -s tests -p "test_*.py" -v

test: release-check check-manifest test-go test-capi test-examples

release-check:
	python3 tools/release_check.py

release-check-strict:
	python3 tools/release_check.py --strict

check-manifest:
	python3 tools/update_manifest.py --check

charts:
	python3 benchmarks/render_charts.py

bench:
	$(GO) test -bench=. -benchmem ./...
