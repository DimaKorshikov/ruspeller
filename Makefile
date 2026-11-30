.PHONY: vet test test-go test-examples release-check release-check-strict check-manifest charts bench build-cli

GO ?= $(shell which go 2>/dev/null || echo $(HOME)/.local/bin/go)

build-cli:
	$(GO) build -ldflags="-s -w" -o bin/ruspell ./cmd/ruspell

vet:
	$(GO) vet ./...

test-go: vet
	$(GO) test -count=1 -v -race ./...

test-examples:
	python3 -m unittest discover -s tests -p "test_*.py" -v

test: release-check check-manifest test-go test-examples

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
