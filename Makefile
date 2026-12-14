GO ?= go

.PHONY: default build vet fmt test testacc generate fetch-spec

default: build

build:
	$(GO) build ./...

vet:
	$(GO) vet ./...

fmt:
	gofmt -s -w -e .

# Unit tests; the acceptance tests skip themselves without TF_ACC.
test:
	$(GO) test ./...

# Acceptance tests against a throwaway vikunja/vikunja container (needs Docker
# and a terraform CLI). The container is removed afterwards.
testacc:
	GO=$(GO) bash scripts/testacc.sh

# Regenerate openapi/openapi.json and internal/client/client.gen.go from the
# committed openapi/swagger.json. Offline.
generate:
	$(GO) generate ./...

# Refresh the committed Swagger 2.0 spec from the live instance (the only step
# that uses the network), then review the diff and run `make generate`.
SPEC_URL ?= https://issues.sandford.house/api/v1/docs.json
fetch-spec:
	curl -fsS -o openapi/swagger.json $(SPEC_URL)
