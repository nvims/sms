# Tools are pinned in go.mod (tool directive) and run with `go tool`.
GO ?= go

.PHONY: check fmt-check pins-check lint test vuln

## check: format check, image pins, lint, tests and vulnerability scan. Must pass before any task is done.
check: fmt-check pins-check lint test vuln

fmt-check:
	@echo "==> gofmt"
	@out="$$(gofmt -l .)"; if [ -n "$$out" ]; then echo "gofmt needed on:"; echo "$$out"; exit 1; fi

# The CI service container must run the same PostgreSQL image as compose.yaml.
pins-check:
	@echo "==> image pins"
	@a="$$(grep -o 'postgres:[^ ]*@sha256:[0-9a-f]*' compose.yaml)"; \
	b="$$(grep -o 'postgres:[^ ]*@sha256:[0-9a-f]*' .github/workflows/ci.yml)"; \
	if [ -z "$$a" ] || [ "$$a" != "$$b" ]; then \
	  echo "PostgreSQL image differs: compose.yaml=$$a ci.yml=$$b"; exit 1; fi

lint:
	@echo "==> golangci-lint"
	@$(GO) tool golangci-lint run ./...

test:
	@echo "==> go test"
	@$(GO) test -race -count=1 ./...

vuln:
	@echo "==> govulncheck"
	@$(GO) tool govulncheck ./...
