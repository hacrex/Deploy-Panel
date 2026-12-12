VERSION ?= 0.0.0-dev
LDFLAGS := -s -w -X main.version=$(VERSION)
REGISTRY ?= ghcr.io/OWNER          # set to the GitHub org/user before cutting a release
SIGN_TOOL ?= cosign                # cosign (sigstore); keyless via OIDC in CI
SBOM_TOOL ?= syft                  # syft SBOM backend (anchore/sbom-action in CI)

.PHONY: build test vet fmt-check schema-check api-check proto-lint proto docker website website-build ci clean sign sbom sign-images sbom-images

# dpd needs CGO (mattn/go-sqlite3). dp-agent and dpctl do not.
build:
	CGO_ENABLED=1 go build -trimpath -ldflags '$(LDFLAGS)' -o bin/dpd ./cmd/dpd
	CGO_ENABLED=0 go build -trimpath -ldflags '$(LDFLAGS)' -o bin/dp-agent ./cmd/dp-agent
	CGO_ENABLED=0 go build -trimpath -ldflags '$(LDFLAGS)' -o bin/dpctl ./cmd/dpctl

test:
	go test ./...

vet:
	go vet ./...

fmt-check:
	@out="$$(gofmt -l .)"; if [ -n "$$out" ]; then echo "needs gofmt:"; echo "$$out"; exit 1; fi

# Applies every migration in order to in-memory SQLite and lints for portability.
schema-check:
	python3 scripts/schema_check.py

# Checks api/openapi.yaml, including that Site enums match the schema. Needs PyYAML.
api-check:
	python3 scripts/api_check.py

proto-lint:
	buf lint
	buf format -d --exit-code

# Generates Go code into gen/. See buf.gen.yaml for the plugins to install.
proto:
	buf generate

docker:
	docker build -f deploy/docker/Dockerfile.dpd -t deploypanel/dpd:dev .
	docker build -f deploy/docker/Dockerfile.dp-agent -t deploypanel/dp-agent:dev .

# Serves the marketing site without a build step.
website:
	python3 -m http.server 4173 --directory website

# Build the DeployPanel SPA (web/) into web/build for embedding into dpd.
# Requires Node.js. The static SPA talks only to the REST API in
# api/openapi.yaml; no Go changes needed. The built output is embedded into
# the dpd binary via //go:embed web/build (root deploypanel package), so run
# this before `go build ./...` if you want a current UI in the binary.
website-build:
	cd web && npm ci && npm run build

ci: fmt-check vet test schema-check api-check

clean:
	rm -rf bin

# --- release signing & SBOM (PRD F-X4) ---
# These mirror .github/workflows/release.yml. sign/sbom expect release artifacts
# under dist/ (produced by the CI build job); run them locally only after
# populating dist/ from a CI run or a local cross-build.

sign: ## Sign dist/SHA256SUMS, dist/sbom.spdx.json and each release binary (keyless cosign)
	@command -v $(SIGN_TOOL) >/dev/null 2>&1 || { echo "$(SIGN_TOOL) not on PATH (install: https://github.com/sigstore/cosign)"; exit 1; }
	mkdir -p dist
	cd dist && sha256sum dpd_linux_amd64 dpd_linux_arm64 dp-agent_linux_amd64 dp-agent_linux_arm64 dpctl_linux_amd64 dpctl_linux_arm64 > SHA256SUMS
	$(SIGN_TOOL) sign-blob --yes --bundle SHA256SUMS.sigstore.json SHA256SUMS
	$(SIGN_TOOL) sign-blob --yes --bundle sbom.spdx.json.sigstore.json sbom.spdx.json
	for b in dpd_linux_amd64 dpd_linux_arm64 dp-agent_linux_amd64 dp-agent_linux_arm64 dpctl_linux_amd64 dpctl_linux_arm64; do $(SIGN_TOOL) sign-blob --yes --bundle $$b.sigstore.json $$b; done

sbom: ## Generate SPDX SBOM for the dist/ binaries (mirrors CI anchore/sbom-action)
	@command -v $(SBOM_TOOL) >/dev/null 2>&1 || { echo "$(SBOM_TOOL) not on PATH (install: https://github.com/anchore/syft)"; exit 1; }
	mkdir -p dist
	$(SBOM_TOOL) dir:dist -o spdx-json=dist/sbom.spdx.json

sign-images: ## cosign sign the published container images (keyless; CI runs this on every v* tag)
	@command -v $(SIGN_TOOL) >/dev/null 2>&1 || { echo "$(SIGN_TOOL) not on PATH (install: https://github.com/sigstore/cosign)"; exit 1; }
	$(SIGN_TOOL) sign --yes $(REGISTRY)/deploypanel/dpd:$(VERSION)
	$(SIGN_TOOL) sign --yes $(REGISTRY)/deploypanel/dp-agent:$(VERSION)

sbom-images: ## Per-image SBOMs for the published container images (needs docker)
	@command -v $(SBOM_TOOL) >/dev/null 2>&1 || { echo "$(SBOM_TOOL) not on PATH (install: https://github.com/anchore/syft)"; exit 1; }
	mkdir -p dist
	$(SBOM_TOOL) docker:$(REGISTRY)/deploypanel/dpd:$(VERSION) -o spdx-json=dist/sbom-image-dpd.spdx.json
	$(SBOM_TOOL) docker:$(REGISTRY)/deploypanel/dp-agent:$(VERSION) -o spdx-json=dist/sbom-image-dp-agent.spdx.json
