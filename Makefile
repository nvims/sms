# Tools are pinned in go.mod (tool directive) and run with `go tool`.
GO ?= go

.PHONY: check fmt-check lint test vuln

## check: format check, lint, tests and vulnerability scan. Must pass before any task is done.
check: fmt-check lint test vuln

fmt-check:
	@echo "==> gofmt"
	@out="$$(gofmt -l .)"; if [ -n "$$out" ]; then echo "gofmt needed on:"; echo "$$out"; exit 1; fi

lint:
	@echo "==> golangci-lint"
	@$(GO) tool golangci-lint run ./...

test:
	@echo "==> go test"
	@$(GO) test -race -count=1 ./...

vuln:
	@echo "==> govulncheck"
	@$(GO) tool govulncheck ./...
