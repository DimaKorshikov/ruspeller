.PHONY: vet test test-go test-examples release-check bench

GO ?= $(shell which go 2>/dev/null || echo $(HOME)/.local/bin/go)

vet:
	$(GO) vet ./...

test-go: vet
	$(GO) test -v -race ./...

test-examples:
	python3 -m unittest discover -s tests -p "test_examples.py" -v

test: release-check test-go test-examples

release-check:
	python3 tools/release_check.py

bench:
	$(GO) test -bench=. -benchmem ./...
