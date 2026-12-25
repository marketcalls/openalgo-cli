VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo "dev")
LDFLAGS := -ldflags "-s -w -X main.version=$(VERSION)"
BINARY := openalgo

# The spec is curated by hand from the OpenAlgo docs (docs/api) and the
# request schemas in restx_api - there is no upstream URL to fetch it from.
SPEC := api/specs/openalgo-api.json

.PHONY: build install test test-integration lint check clean generate spec-check release

build:
	go build $(LDFLAGS) -o bin/$(BINARY) ./cmd/openalgo

install:
	go install $(LDFLAGS) ./cmd/openalgo

# internal/terminal alone takes about 5 minutes with the race detector on a fast computer.
test:
	go test -race -timeout 25m ./...

check: lint test build

test-integration:
	go test -v -tags integration -count=1 -timeout 5m ./test/integration/...

lint:
	golangci-lint run ./...

clean:
	rm -rf bin/

generate:
	go run ./cmd/generate

spec-check:
	@python3 -m json.tool $(SPEC) >/dev/null && echo "$(SPEC): valid JSON"
	@python3 -c 'import json,sys; s=json.load(open("$(SPEC)")); ops=[o["operationId"] for p in s["paths"].values() for o in p.values() if isinstance(o,dict) and "operationId" in o]; dup=sorted({x for x in ops if ops.count(x)>1}); sys.exit("duplicate operationIds: "+", ".join(dup)) if dup else print(str(len(ops))+" operations, operationIds unique")'
	@printf 'Run `make generate` to apply spec changes.\n'

# Tags the commit that is on main: make release VERSION=v0.1.0
# The release workflow then tests it and makes a draft, which a person publishes.
RELEASE_TAG := ^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-rc\.[1-9][0-9]*)?$$

release:
	@if [ '$(origin VERSION)' != 'command line' ]; then echo "error: name the version: make release VERSION=v0.1.0" >&2; exit 1; fi
	@if ! printf '%s\n' '$(VERSION)' | grep -Eq '$(RELEASE_TAG)'; then echo "error: $(VERSION) is not a version such as v0.1.0 or v0.1.0-rc.1" >&2; exit 1; fi
	@if [ -n "$$(git status --porcelain)" ]; then echo "error: working tree is dirty" >&2; exit 1; fi
	@git fetch --quiet --tags origin
	@if [ "$$(git rev-parse HEAD)" != "$$(git rev-parse origin/main)" ]; then echo "error: HEAD is not origin/main" >&2; exit 1; fi
	@LAST=$$(git -c versionsort.suffix=- tag -l 'v*' --sort=-v:refname | grep -E '$(RELEASE_TAG)' | head -1); \
	key() { echo "$$1" | sed 's/^v//; s/-rc\./ 0 /; s/\./ /g' | awk '{ printf "%09d%09d%09d%d%09d", $$1, $$2, $$3, (NF == 3), $$5 }'; }; \
	if [ -n "$$LAST" ] && ! awk "BEGIN { exit !(\"$$(key '$(VERSION)')\" > \"$$(key "$$LAST")\") }"; then \
		echo "error: $(VERSION) is not above the last release $$LAST" >&2; exit 1; \
	fi; \
	echo "$${LAST:-no release} -> $(VERSION)"; \
	read -p "Tag $(VERSION) and push? [y/N] " confirm; \
	if [ "$$confirm" != "y" ] && [ "$$confirm" != "Y" ]; then echo "Aborted."; exit 1; fi; \
	git tag -a '$(VERSION)' -m 'Release $(VERSION)' && git push origin '$(VERSION)' || exit 1; \
	echo "Tagged $(VERSION). The workflow at https://github.com/marketcalls/openalgo-cli/actions makes a draft."; \
	echo "Check the draft and publish it at https://github.com/marketcalls/openalgo-cli/releases"
