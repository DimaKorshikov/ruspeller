.PHONY: vet test release-check

vet:
	go vet ./...

test:
	go test -v -race ./...

release-check: vet test
	@echo "OK: ruspell baseline checks passed"
