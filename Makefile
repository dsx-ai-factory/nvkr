# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# nvkr — Definition -> Run -> Release tooling.
# Run `make help` for targets. `make check` is the code gate; `make ci-check` runs every
# merge-gate check that can run locally.

BIN         := bin/nvkr
DEMO_BIN    ?= bin/nvke-demo
DEMO_TEST_BIN ?= bin/nvke-demo.test
PKG         := ./...
# Optional diagnostic flags, e.g. GO_TEST_FLAGS=-json for CI timing capture.
GO_TEST_FLAGS ?=
# Bound each package explicitly; the local unsharded suite can exceed Go's
# implicit 10-minute default. Hosted shards have a separate ten-minute job budget.
GO_TEST_TIMEOUT ?= 20m
# CI splits the ordinary suite; reproduce any matrix entry with make test-shard.
TEST_SHARD_GROUP ?=
TEST_SHARD_INDEX ?=
# Dispatch is explicit about the repository: a checkout may have a fork and upstream.
PIPELINE_DEV_REPO ?=
export PIPELINE_DEV_REPO
# Module source dirs only (never the vendored trees checked out under .nvkr/).
GOSRC       := client cmd internal pkg inputs/catalogs/nvke/machineimage
GO_VERSION  := $(shell cat .go-version 2>/dev/null)
VERSION     ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT      := $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)
# Only version+commit are stamped (both git-derived, deterministic) — no build
# date, so the tool binary itself stays reproducible in nvkr's own spirit.
LDFLAGS     := -X main.version=$(VERSION) -X main.commit=$(COMMIT)

# Authority-bearing build profiles pin their own toolchain identity. For the
# repository dev loop, GOTOOLCHAIN=local prevents an implicit toolchain download;
# .go-version pins the exact Go patch used by CI. Keep local builds and scans
# on that patch without implicitly downloading a toolchain.
GOTOOLCHAIN ?= local
export GOTOOLCHAIN

.DEFAULT_GOAL := help

.PHONY: help
help: ## Show this help.
	@awk 'BEGIN{FS=":.*## "}/^[a-zA-Z0-9_-]+:.*## /{printf "  \033[36m%-13s\033[0m %s\n",$$1,$$2}' $(MAKEFILE_LIST)

.PHONY: info
info: ## Print version / toolchain info.
	@echo "version:     $(VERSION)"
	@echo "commit:      $(COMMIT)"
	@echo "go:          $(GO_VERSION)"
	@echo "gotoolchain: $(GOTOOLCHAIN)"

.PHONY: build
build: go-version-check ## Compile the nvkr binary.
	go build -ldflags '$(LDFLAGS)' -o $(BIN) ./cmd/nvkr
	chmod 0755 $(BIN)

.PHONY: demo demo-test-bin
demo: go-version-check ## Build the downstream Go local NVKE demo CLI (calls nvkr).
	go -C demos/nvke build -o $(abspath $(DEMO_BIN)) ./cmd/nvke-demo
	chmod 0755 $(DEMO_BIN)

demo-test-bin: go-version-check ## Compile opt-in native NVKE E2E tests; does not run them.
	go -C demos/nvke test -c -o $(abspath $(DEMO_TEST_BIN)) ./internal/nvkedemo

.PHONY: nightly-preflight
nightly-preflight: ## Check native NVKE toolchain preparation without building artifacts or starting VMs (Linux, Docker).
ifeq ($(shell uname -s),Linux)
nightly-preflight: build demo-test-bin
	"$(DEMO_TEST_BIN)" -test.list '^TestNightlyPreflight$$' | grep -Fx TestNightlyPreflight
	NVKR_NIGHTLY_PREFLIGHT=1 "$(DEMO_TEST_BIN)" -test.run '^TestNightlyPreflight$$' -test.v -test.timeout=80m
else
	@echo 'ERROR: nightly-preflight requires native Linux and Docker' >&2; exit 1
endif

.PHONY: verify-ovn-repository
verify-ovn-repository: go-version-check ## Select the native NVKE disk, build OVN debs, import them and compare the Packages index (Linux, Docker).
	@go test -list '^TestOVNRepositoryReplay$$' ./pkg/nvkr/factory | grep -Fx TestOVNRepositoryReplay
	NVKR_VERIFY_OVN_REPOSITORY=1 go test -count=1 -v -timeout=125m -run '^TestOVNRepositoryReplay$$' ./pkg/nvkr/factory

.PHONY: demo-check
demo-check: go-version-check ## Check the separate NVKE demo module (format, vet, build, test, lint, vulnerabilities).
	$(MAKE) -C demos/nvke check

.PHONY: install
install: ## Install nvkr into $$(go env GOBIN).
	go install -ldflags '$(LDFLAGS)' ./cmd/nvkr

.PHONY: nvkr-exec-helper
nvkr-exec-helper: ## Reproducibly build the ADR-18 nvkr-exec helper binaries + write the lock (ARGS=--image also assembles the image).
	@bash toolchains/nvkr-exec/build-nvkr-exec.sh $(ARGS)

.PHONY: go-version-check
go-version-check: ## Require the exact Go patch pinned in .go-version.
	@actual="$$(go env GOVERSION)"; expected="go$(GO_VERSION)"; \
	  test "$$actual" = "$$expected" || { echo "Go $$actual does not match pinned $$expected" >&2; exit 1; }

.PHONY: fmt
fmt: ## Format code (gofmt -s -w).
	gofmt -s -w $(GOSRC)

.PHONY: fmt-check
fmt-check: ## Check formatting (CI-friendly, no writes).
	@unformatted="$$(gofmt -l $(GOSRC))" || exit $$?; \
	  test -z "$$unformatted" || { echo "unformatted files — run 'make fmt':"; printf '%s\n' "$$unformatted"; exit 1; }
	@echo "formatting ok"

.PHONY: vet
vet: ## Run go vet.
	go vet $(PKG)

.PHONY: lint
lint: ## Run golangci-lint (see .golangci.yml; install: https://golangci-lint.run).
	@command -v golangci-lint >/dev/null 2>&1 || { echo "golangci-lint not installed — https://golangci-lint.run/welcome/install/"; exit 1; }
	golangci-lint run

.PHONY: shellcheck
shellcheck: ## Check executable shell surfaces for warning-or-higher defects.
	@command -v shellcheck >/dev/null 2>&1 || { echo "shellcheck not installed — https://www.shellcheck.net/"; exit 1; }
	shellcheck -S warning scripts/*.sh demos/*.sh toolchains/**/*.sh
	@# Catalog argv supplies -e; the catalog renderer supplies .Arch. Lint the
	@# same context without adding headers or changing identity-bearing file bytes.
	@set -e; for spec in \
	 bash:inputs/catalogs/accelerated-clusters/scripts/build-nvke-bundle.sh.tmpl \
	 bash:inputs/catalogs/node-images/scripts/build-nvke-cni-ovn.sh.tmpl \
	 bash:inputs/catalogs/node-images/scripts/build-nvke-kubeadm-distro.sh.tmpl \
	 bash:inputs/catalogs/ovn/nvidia/scripts/build-nvke-cni-ovn.sh.tmpl \
	 bash:inputs/catalogs/ovn/upstream/scripts/build-nvke-cni-ovn.sh.tmpl \
	 sh:inputs/catalogs/nvsentinel/scripts/build-go-image.sh.tmpl; do \
	 script=$${spec#*:}; dialect=$${spec%%:*}; \
	 for arch in amd64 arm64; do \
	   body=$$(sed 's/{{\.Arch}}/'"$$arch"'/g' "$$script"); \
	   echo "shellcheck $$script ($$arch, $$dialect)"; \
	   printf 'set -e\n%s\n' "$$body" | shellcheck -S warning -s "$$dialect" -; \
	 done; done

.PHONY: vulncheck
vulncheck: go-version-check ## Check reachable Go vulnerabilities using the pinned upstream scanner.
	GOBIN="$(CURDIR)/bin" go -C toolchains/govulncheck install tool
	"$(CURDIR)/bin/govulncheck" ./...

# Tool modules have no local packages: scan their explicit tool entry points,
# not ./... (which would match nothing). Keep the root vulncheck gate unchanged.
.PHONY: vulncheck-tools
vulncheck-tools: go-version-check ## Report nested Go tool vulnerabilities; errors mean incomplete coverage.
	GOBIN="$(CURDIR)/bin" go -C toolchains/govulncheck install tool
	@incomplete=0; \
	for scope in toolchains/actionlint:github.com/rhysd/actionlint/cmd/actionlint toolchains/govulncheck:golang.org/x/vuln/cmd/govulncheck; do \
	  module=$${scope%%:*}; package=$${scope#*:}; status=0; \
	  echo "Scanning $$module ($$package)"; \
	  "$(CURDIR)/bin/govulncheck" -C "$$module" "$$package" || status=$$?; \
	  case $$status in \
	    0) echo "$$module: complete, no reachable findings" ;; \
	    3) echo "$$module: findings (report-only)" ;; \
	    *) echo "$$module: INCOMPLETE (scanner exit $$status)"; incomplete=1 ;; \
	  esac; \
	done; \
	exit $$incomplete

.PHONY: actionlint
actionlint: go-version-check ## Lint GitHub workflows with the actionlint pinned in toolchains/actionlint.
	@# actionlint silently skips its run-script checks when shellcheck is absent.
	@command -v shellcheck >/dev/null 2>&1 || { echo "shellcheck not installed — https://www.shellcheck.net/"; exit 1; }
	GOBIN="$(CURDIR)/bin" go -C toolchains/actionlint install tool
	"$(CURDIR)/bin/actionlint"

.PHONY: continue-on-error-check
continue-on-error-check: ## Reject additional report-only Merge Gate steps (GATE_BASE_SHA defaults to HEAD).
	bash scripts/continue-on-error-check.sh "$${GATE_BASE_SHA:-HEAD}"

METRICS_OUT ?= $(CURDIR)/.nvkr/metrics
export METRICS_OUT

.PHONY: metrics-harvest metrics
metrics-harvest: ## Summarize yesterday's last green push test streams.
	bash scripts/project-metrics.sh harvest "$$METRICS_OUT"

metrics: ## Collect weekly project metrics into a fresh METRICS_OUT directory.
	bash scripts/project-metrics.sh collect "$$METRICS_OUT"

# Optional diagnostic, not an admission gate. A failed collection returns nonzero.
ZIZMOR_REPORT_DIR ?= $(CURDIR)/.nvkr/zizmor-report
export ZIZMOR_REPORT_DIR

.PHONY: zizmor-report
zizmor-report: ## Report offline workflow security findings with checksum-pinned zizmor (shell, jq, curl, tar).
	bash scripts/zizmor-report.sh

.PHONY: test-workflow-scripts
test-workflow-scripts: ## Test the triage and PR-metadata workflow scripts (needs node and npm).
	@command -v node >/dev/null 2>&1 || { echo "node not installed — https://nodejs.org/" >&2; exit 1; }
	npm ci --prefix .github/scripts --ignore-scripts --no-audit --no-fund
	node --test .github/scripts/triage.test.cjs

.PHONY: test
test: ## Fast default tests for CI and agents (no extended fixtures or instrumentation).
	go test -timeout $(GO_TEST_TIMEOUT) $(GO_TEST_FLAGS) $(PKG)

.PHONY: ci-test-shard
ci-test-shard: go-version-check ## Build the CI shard runner with direct signal handling.
	go build -o bin/nvkr-ci-test-shard ./internal/citestshard

.PHONY: test-shard
test-shard: ci-test-shard ## Reproduce one CI test shard (TEST_SHARD_GROUP and TEST_SHARD_INDEX required).
	exec ./bin/nvkr-ci-test-shard --group '$(TEST_SHARD_GROUP)' --index '$(TEST_SHARD_INDEX)' --timeout '$(GO_TEST_TIMEOUT)'

.PHONY: test-upstream-pins
test-upstream-pins: go-version-check ## Compare Packer files and NVKE inputs with the pinned public sources.
	NVKR_TEST_EXTENDED=1 go test -count=1 -timeout=4m -p=1 \
		./toolchains/nvkr-packer ./pkg/nvkr/catalog ./pkg/nvkr/lifecycle/inputcontract

.PHONY: test-race
test-race: ## Opt-in race detection and coverage for the default suite.
	go test -timeout 20m -race -covermode=atomic -coverprofile=coverage.out $(GO_TEST_FLAGS) $(PKG)
	@go tool cover -func=coverage.out | tail -1

.PHONY: test-full
test-full: ## Include extended capacity/integration fixtures with race + coverage.
	NVKR_TEST_EXTENDED=1 $(MAKE) test-race

.PHONY: test-ci-tools
test-ci-tools: ## Check CI tooling, local adapters and the catalog renderer with Go and shell tools.
	go test ./internal/citestshard ./internal/gennotices -count=1
	go test ./internal/checkdocs -count=1
	go test ./scripts -run 'TestMaintainedGeneration|TestCITestSummary|TestDemoShellTools|TestProjectMetrics' -count=1
	go test ./internal/cicontract -run 'TestDemoHTML|TestHeartbeat|TestVulncheckTools|TestPipelineDev|TestZizmor' -count=1
	go -C inputs/catalogs/nvke/machineimage vet ./...
	go -C inputs/catalogs/nvke/machineimage test ./... -count=1

.PHONY: cover
cover: test-race ## Open the HTML coverage report in a browser.
	go tool cover -html=coverage.out

.PHONY: tidy
tidy: ## Format + tidy application and catalog renderer modules.
	gofmt -s -w $(GOSRC)
	go mod tidy
	go -C inputs/catalogs/nvke/machineimage mod tidy
	$(MAKE) -C demos/nvke tidy

.PHONY: notices
notices: ## Regenerate THIRD_PARTY_NOTICES.md from the linked module set.
	./scripts/gen-notices.sh

.PHONY: notices-check
notices-check: ## Verify THIRD_PARTY_NOTICES.md matches the linked module set (drift gate).
	./scripts/gen-notices.sh --check

.PHONY: changelog
changelog: ## Regenerate CHANGELOG.md from release tags; RELEASE_TAG=<tag> requires a heading for that tag (full history, Node.js and npm).
	@test "$$(git rev-parse --is-shallow-repository)" = false || { echo "changelog requires full Git history" >&2; exit 1; }
	npm ci --prefix tools/git-cliff --include=optional --ignore-scripts --no-audit --no-fund
	bash scripts/generate-changelog.sh

# Only the pages listed in docs/index.yml are published to the Fern site; contributor,
# ADR and evidence documents stay on GitHub and are not checked here.
#
# The Fern CLI and its dependencies are locked with integrity hashes in
# tools/fern/package-lock.json, and fern/fern.config.json names the same version.
# `make fern-install` is the only install path, for local use and CI alike. Every Fern
# invocation sets FERN_NO_VERSION_REDIRECTION so the CLI never swaps itself for a
# version that a fern.config.json names; update the pin as a reviewed dependency change.
#
# The Fern checks run on an isolated copy holding only index.yml, the listed pages and
# fern/ without its registered versions. A link from a published page to anything else
# in the repository (an unpublished page, source, a script) therefore fails here the
# way it is a dead link on the site, instead of resolving against the full checkout.
# Registered release snapshots are materialized only when publishing, so they are
# left out of this check. `broken-links --strict` is required: without it Fern prints
# the errors and still exits 0.
FERN := $(CURDIR)/tools/fern/node_modules/.bin/fern
DOCS_PAGES := $(shell sed -n 's|^ *path: \(.*\.md\)$$|docs/\1|p' docs/index.yml 2>/dev/null)

.PHONY: fern-install
fern-install: ## Install the locked Fern CLI into tools/fern (needs node and npm).
	npm ci --prefix tools/fern --omit=optional --ignore-scripts --no-audit --no-fund

.PHONY: docs-check
docs-check: ## Validate the published Fern docs (needs Go, node and `make fern-install`).
	@[ -x "$(FERN)" ] || { echo "locked Fern CLI not installed — run make fern-install" >&2; exit 1; }
	@[ -n "$(DOCS_PAGES)" ] || { echo "no pages listed in docs/index.yml" >&2; exit 1; }
	go run ./internal/checkdocs $(DOCS_PAGES)
	@set -e; \
	 work="$$(mktemp -d)"; trap 'rm -rf "$$work"' EXIT; \
	 tar -cf - docs/index.yml $(DOCS_PAGES) | tar -xf - -C "$$work"; \
	 mkdir "$$work/fern"; \
	 for f in fern/*; do [ "$${f##*/}" = versions ] || cp -R "$$f" "$$work/fern/"; done; \
	 if grep -q '^ *versions:' "$$work/fern/docs.yml"; then \
	   command -v yq >/dev/null 2>&1 || { echo "yq is required to ignore registered versions in fern/docs.yml" >&2; exit 1; }; \
	   yq -i 'del(.products[].versions)' "$$work/fern/docs.yml"; \
	 fi; \
	 cd "$$work"; export FERN_NO_VERSION_REDIRECTION=true; \
	 echo "fern check"; "$(FERN)" check; \
	 echo "fern docs md check"; "$(FERN)" docs md check; \
	 echo "fern docs broken-links --strict"; "$(FERN)" docs broken-links --strict

ADDLICENSE_VERSION := v1.1.1
LICENSE_HOLDER     := NVIDIA CORPORATION & AFFILIATES
# Not stamped: generated or machine-managed files, files tests compare byte for
# byte, recorded evidence and example data, templates that emit workflows, and
# build output. Keep LICENSE_UNCHECKED in step with LICENSE_IGNORES. Named
# development bundles generate nvkr-dev-<name>.yml beside the authored files in
# LICENSE_AUTHORED, which the second check still requires to carry a header.
LICENSE_IGNORES := -ignore '**/testdata/**' -ignore '**/pins.lock.yaml' \
	-ignore '.github/nvkr-plan-store/**/*.sh' \
	-ignore '.github/workflows/nvkr-run.yml' -ignore '.github/workflows/nvkr-qualify.yml' \
	-ignore '.github/workflows/nvkr-run-*.yml' \
	-ignore '.github/workflows/nvkr-qualify-*.yml' -ignore '.github/workflows/nvkr-smoke-*.yml' \
	-ignore '.github/workflows/nvkr-*__partition-[0-9][0-9].yml' \
	-ignore '.github/workflows/nvkr-*__w-*.yml' \
	-ignore '.github/workflows/nvkr-dev-*.yml' \
	-ignore '.github/workflows/nvkr-smoke.yml' -ignore '.github/workflows/nvkr-dev.yml' -ignore '**/*.tmpl' \
	-ignore 'docs/evidence/**' -ignore 'docs/**/*.yaml' -ignore 'docs/**/*.yml' \
	-ignore '.nvkr/**' -ignore '.nvkr-inputs/**' -ignore '.claude/**' -ignore 'bin/**'
LICENSE_UNCHECKED := (^|/)testdata/|pins\.lock\.yaml$$|^\.github/nvkr-plan-store/(scripts/.+@[0-9a-f]{12}|[0-9a-f]{64})\.sh$$|^\.github/workflows/nvkr-(run(-[a-z0-9-]+)?|qualify(-[a-z0-9-]+)?|smoke(-[a-z0-9-]+)?|dev(-[a-z0-9-]+)?)(__partition-[0-9]{2}|__w-[a-z0-9-]+)?\.yml$$|\.tmpl$$|^docs/evidence/|^docs/.*\.ya?ml$$|^\.nvkr(-inputs)?/|^\.claude/|^bin/
LICENSE_AUTHORED := ^\.github/workflows/nvkr-dev-cleanup\.yml$$
LICENSE_SOURCES := git ls-files '*.go' '*.py' '*.sh' '*.yaml' '*.yml' '*.jq' '*Dockerfile*' '*Makefile'
ADDLICENSE := go run github.com/google/addlicense@$(ADDLICENSE_VERSION)
# addlicense walks every directory under its argument, including untracked ones
# such as other worktrees, so hand it Git's file list instead of ".".
LICENSE_FILES := git ls-files -z --cached --others --exclude-standard

.PHONY: license
license: ## Add the SPDX license header to source files that lack one.
	$(LICENSE_FILES) | xargs -0 $(ADDLICENSE) -f scripts/license-header.tmpl -c "$(LICENSE_HOLDER)" $(LICENSE_IGNORES)

.PHONY: definitions-location-check
definitions-location-check: ## Fail when a file is tracked under the retired top-level definitions/ directory.
	@files=$$(git ls-files -- ':/definitions') || exit 1; \
	if [ -n "$$files" ]; then printf '%s\n' "$$files" >&2; \
		echo "ERROR: authored Definitions belong under inputs/ (see inputs/README.md), not top-level definitions/" >&2; exit 1; fi

.PHONY: license-header-check
license-header-check: ## Fail when a source file has no license header.
	@$(LICENSE_FILES) | xargs -0 $(ADDLICENSE) -check -f scripts/license-header.tmpl -c "$(LICENSE_HOLDER)" $(LICENSE_IGNORES) \
		|| { echo "ERROR: the files above have no license header; run 'make license'" >&2; exit 1; }
	@# addlicense accepts a file that merely mentions "copyright" near the top, so also
	@# require a license line in the first 20 lines of every tracked source file.
	@missing=$$({ $(LICENSE_SOURCES) | grep -v -E '$(LICENSE_UNCHECKED)'; $(LICENSE_SOURCES) | grep -E '$(LICENSE_AUTHORED)'; } \
		| while read -r f; do \
			head -20 "$$f" | grep -q -E 'SPDX-License-Identifier|Licensed under the Apache License' || echo "$$f"; \
		done); \
	 [ -z "$$missing" ] || { echo "ERROR: no license line in the first 20 lines of:"; echo "$$missing" | sed 's/^/    /'; echo "Run 'make license'; add the header by hand to a Makefile or *.jq." >&2; exit 1; }

.PHONY: prepush-check
prepush-check: ## Check for missing upstream main commits that affect generation.
	bash scripts/merge-main.sh --check

.PHONY: merge-main
merge-main: ## Merge current upstream main, regenerate, check, and create a signed DCO merge (ARGS=--continue to resume).
	bash scripts/merge-main.sh $(ARGS)

.PHONY: workflow-generator
workflow-generator: go-version-check
	@# The generator version is an input to regeneration (ADR-21 §1) and is recorded
	@# in .github/nvkr-run-nvke/plan.json as `generatorVersion`. Building via `make build`,
	@# whose version comes from `git describe`, therefore always reports drift. Build
	@# the generator with the same canonical version string the generated Run
	@# workflow uses, so this target is reproducible locally and in CI.
	CGO_ENABLED=0 go build -trimpath \
		-ldflags '-X main.version=dev -X main.commit=unknown' \
		-o bin/nvkr-exec ./cmd/nvkr

# Diagnostic: `make workflows-check PROJECTION_PILOT=in-process` checks the
# production and development producer bundles through the reference projection
# plugin over that transport. Qualification workflows and runtime bundles stay core-only.
PROJECTION_PILOT ?=
PROJECTION_PILOT_FLAG = $(if $(PROJECTION_PILOT),--projection-pilot=$(PROJECTION_PILOT))

.PHONY: workflows-check
workflows-check: workflow-generator producer-overlays-check catalog-refresh-check catalog-index-check ## Check every maintained producer and qualification bundle from the authored inventory.
	bin/nvkr-exec definition pin --check --definition $(NVKE_COMPOSITE)
	bin/nvkr-exec definition pin --check --definition $(NVKE_RELEASE)
	bash scripts/generate-maintained.sh --check $(PROJECTION_PILOT_FLAG)

.PHONY: plan-index-check
plan-index-check: workflow-generator ## Reconstruct descriptive Plan-store navigation; optionally retain PLAN_INDEX_OUTPUT.
	bash scripts/check-plan-index.sh

.PHONY: producer-overlays-check producer-overlays-generate
producer-overlays-check: workflow-generator ## Check configured producer copies and predecessor bindings.
	bin/nvkr-exec catalog regenerate-overlays --overlay-inputs inputs/policies/ovn-producer-overlays.json --check

producer-overlays-generate: workflow-generator ## Regenerate configured producer copies and predecessor bindings.
	bin/nvkr-exec catalog regenerate-overlays --overlay-inputs inputs/policies/ovn-producer-overlays.json

# Maintained catalog sources are public and fetched anonymously.

.PHONY: catalog-index-check catalog-index-generate
catalog-index-check: workflow-generator ## Check the offline catalog inventory for drift.
	@rendered="$$(mktemp)" && trap 'rm -f "$$rendered"' EXIT && \
	 bin/nvkr-exec catalog index --catalog inputs/catalogs --ui plain > "$$rendered" && \
	 { diff -u inputs/catalogs/INDEX.md "$$rendered" || { echo "run 'make catalog-index-generate'" >&2; exit 1; }; }

catalog-index-generate: workflow-generator ## Regenerate the offline catalog inventory.
	@rendered="$$(mktemp)" && trap 'rm -f "$$rendered"' EXIT && \
	 bin/nvkr-exec catalog index --catalog inputs/catalogs --ui plain > "$$rendered" && \
	 chmod 0644 "$$rendered" && mv "$$rendered" inputs/catalogs/INDEX.md

.PHONY: catalog-refresh-check
catalog-refresh-check: workflow-generator ## Check the installed catalog refresh workflow against `catalog update-ci`.
	@# The installed file is generated, so it must equal the renderer's output for the
	@# same source option and the canonical generator stamp. Regenerate it with
	@# `make catalog-refresh-generate`; never edit the file by hand.
	@rendered="$$(mktemp)" && trap 'rm -f "$$rendered"' EXIT && \
	 bin/nvkr-exec catalog update-ci > "$$rendered" && \
	 { diff -u .github/workflows/catalog-refresh.yaml "$$rendered" || { \
	   echo "catalog-refresh.yaml differs from catalog update-ci output; regenerate it from the generator" >&2; exit 1; }; }

.PHONY: catalog-refresh-generate
catalog-refresh-generate: workflow-generator ## Regenerate the installed catalog refresh workflow with the canonical generator stamp.
	@# Render to a temporary file and replace the installed workflow only after the renderer
	@# succeeds: a refused render (source, stamp or closure admission) leaves it untouched.
	@rendered="$$(mktemp .github/workflows/.catalog-refresh.XXXXXX)" && trap 'rm -f "$$rendered"' EXIT && \
	 bin/nvkr-exec catalog update-ci > "$$rendered" && \
	 chmod 0644 "$$rendered" && mv "$$rendered" .github/workflows/catalog-refresh.yaml

.PHONY: maintained-bundles-generate workflows-generate
maintained-bundles-generate: workflow-generator ## Regenerate all maintained producer and qualifier owners together.
	bash scripts/generate-maintained.sh

workflows-generate: maintained-bundles-generate ## Regenerate all maintained bundles and the catalog-refresh workflow.
	$(MAKE) catalog-refresh-generate

# Composite member pin admission is independent of bundle inventory admission.
NVKE_COMPOSITE := inputs/definitions/nvke/nvke.composite.yaml
NVKE_RELEASE := inputs/definitions/nvke/nvke-release.composite.yaml

.PHONY: nvke-generate nvke-check
nvke-generate: maintained-bundles-generate ## Regenerate all maintained owners for an NVKE production change.

nvke-check: workflow-generator ## Check NVKE member pins and generation.
	bin/nvkr-exec definition pin --check --definition $(NVKE_COMPOSITE)
	bin/nvkr-exec definition pin --check --definition $(NVKE_RELEASE)
	bash scripts/generate-maintained.sh --group main --check $(PROJECTION_PILOT_FLAG)

.PHONY: pipeline-dev-generate pipeline-dev-check
pipeline-dev-generate: maintained-bundles-generate ## Regenerate all maintained owners for a development change.

pipeline-dev-check: workflow-generator ## Check development workflow generation.
	bash scripts/generate-maintained.sh --group development --check $(PROJECTION_PILOT_FLAG)

.PHONY: pipeline-dev-run
pipeline-dev-run: pipeline-dev-check ## Dispatch the clean, pushed current branch (PIPELINE_DEV_REPO=owner/repo).
	bash scripts/pipeline-dev.sh --repo "$$PIPELINE_DEV_REPO"

.PHONY: check
check: go-version-check fmt-check definitions-location-check license-header-check vet lint shellcheck test-ci-tools test vulncheck ## Code gate: format, Definition location, license, vet, lint, shell, tool tests, Go tests, vulnerabilities.

# Every merge-gate check that can run locally; CI runs `make test` as test-shard
# slices. internal/cicontract requires this list to equal the make targets the
# merge gate runs. CodeQL and the DCO App run only on GitHub.
# Checks needing extra tools or network access run before the long test suite.
CI_CHECKS := fmt-check definitions-location-check license-header-check shellcheck actionlint continue-on-error-check test-workflow-scripts \
	management-catalog-check notices-check workflows-check plan-index-check docs-check vet test-ci-tools build lint vulncheck test test-upstream-pins demo-hello demo-check test-boot-s3 test-file-sbom

# Native Linux prepares authenticated diagnostic inputs. A standalone caller can
# provide matching AICR and chart archives for its host; this does not prove a Run.
.PHONY: management-catalog-check
management-catalog-check: ## Resolve, bundle, verify and Helm-render management configs.
	@if [ -n "$(MANAGEMENT_AICR)" ] && [ -n "$(MANAGEMENT_CHARTS)" ]; then \
	  bash scripts/check-management-catalog.sh "$(MANAGEMENT_AICR)" "$(MANAGEMENT_CHARTS)"; \
	elif [ -n "$(MANAGEMENT_AICR)$(MANAGEMENT_CHARTS)" ]; then \
	  echo 'MANAGEMENT_AICR and MANAGEMENT_CHARTS must be supplied together' >&2; exit 16; \
	else \
	  work=$$(mktemp -d); \
	  bash scripts/prepare-management-check-inputs.sh "$$work" && \
	  PATH="$$work/bin:$$PATH" bash scripts/check-management-catalog.sh "$$work/bin/aicr" "$$work/charts"; \
	fi

.PHONY: ci-check
ci-check: go-version-check $(CI_CHECKS) ## Complete local merge gate (needs public NVKE access, Node and Fern; see CONTRIBUTING.md).

.PHONY: clean
clean: ## Remove build output, coverage, and the local engine workspace.
	go clean
	rm -rf bin coverage.out .nvkr/work

.PHONY: run-resolve
run-resolve: build ## Resolve the pinned kubectl producer and print its build graph.
	$(BIN) resolve --catalog testdata/catalogs/kubernetes-layered --component kubectl --platform linux/amd64

.PHONY: demo-hello
demo-hello: ## Build and verify the hello demo (requires running Docker).
	bash demos/demo-local.sh --out "$$(mktemp -d)/hello"

.PHONY: e2e-quick
e2e-quick: export GOMAXPROCS := 2
e2e-quick: export GOFLAGS := -p=2
e2e-quick: build ## Build, publish, recover and smoke hello; unsigned qualification (Docker or CONTAINER_RUNTIME=podman).
	go run ./internal/quicke2e

.PHONY: e2e-local-publication
e2e-local-publication: export GOMAXPROCS := 2
e2e-local-publication: export GOFLAGS := -p=2
e2e-local-publication: build ## Publish hello under the local publication profile: ephemeral-key signing, a throwaway TLS S3 copy and local-lane verification (Linux AMD64, Docker).
	go run ./internal/quicke2e local-publication

.PHONY: e2e-local-boot
e2e-local-boot: export GOMAXPROCS := 2
e2e-local-boot: export GOFLAGS := -p=2
# A static build makes the Run's contained helper a copy of the tagged binary; a
# source-built helper would drop the tag and refuse the mock Plan.
e2e-local-boot: export CGO_ENABLED := 0
e2e-local-boot: go-version-check ## Selective boot under the local publication profile with the TEST-ONLY mock disk build (nvkrbootmock; Linux AMD64, Docker).
	go test -tags nvkrbootmock ./pkg/nvkr/definition ./pkg/nvkr/factory -run 'DiskEvidenceOutsideARC|InstalledPackageEvidence|LocalBootMock' -count=1
	go test -tags nvkrbootmock ./pkg/nvkr/delivery -run 'BinaryBoot|BinaryBundleBoot' -count=1 -timeout=2m
	go build -tags nvkrbootmock -o bin/nvkr-bootmock ./cmd/nvkr
	go run -tags nvkrbootmock ./internal/quicke2e local-boot

.PHONY: test-boot-s3
test-boot-s3: go-version-check ## Publish and S3-only verify selected boot assets against a throwaway SeaweedFS (Docker).
	bash scripts/boot-s3-harness.sh test

.PHONY: test-file-sbom
test-file-sbom: go-version-check ## Scan file payloads with catalog-pinned Syft (native Linux AMD64 or ARM64, network).
	@if [ "$$(uname -s)" != Linux ]; then \
		echo 'SKIP test-file-sbom: held scanner execution requires native Linux AMD64 or ARM64; hosted CI exercises both.'; \
	else \
		NVKR_TEST_FILE_SBOM=1 go test ./pkg/nvkr/sbom ./pkg/nvkr/factory -p 1 -run 'TestFilePayload' -count=1 -timeout=5m; \
	fi

.PHONY: test-gitlab-docker
test-gitlab-docker: go-version-check ## Run the real, owned GitLab server/Runner nvkectl integration (Docker, 12 GiB RAM).
	bash scripts/test-gitlab-docker.sh
