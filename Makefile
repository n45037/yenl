# yenl - stream a YAML file into KEY="value" lines.
#
#   make              list all targets
#   make check        format check, vet and tests
#   make build-all    cross compile into dist/
#
# Needs Go (minimum version is in go.mod) and a POSIX shell (Linux, macOS,
# WSL, Git Bash).

BINARY     := yenl
GO         ?= go
GOFMT      ?= $(shell $(GO) env GOROOT)/bin/gofmt
BIN_DIR    := bin
DIST_DIR   := dist
COVER_FILE := coverage.out
COVER_HTML := coverage.html

# The code is pure Go, so cross compiling needs no C toolchain (builds run with
# CGO_ENABLED=0). Add or remove entries here, see "go tool dist list" for the
# combinations your Go version supports.
PLATFORMS := linux/amd64 linux/arm64 \
             darwin/amd64 darwin/arm64 \
             windows/amd64 windows/arm64

# -trimpath: no local paths in the binary, -s -w: strip symbols and DWARF
BUILDFLAGS := -trimpath -ldflags "-s -w"

GO_SOURCES := $(shell find . -name '*.go' -not -path './$(DIST_DIR)/*' -not -path './$(BIN_DIR)/*') go.mod
HOST_EXE   := $(shell $(GO) env GOEXE)
SHA256     := $(shell command -v sha256sum >/dev/null 2>&1 && echo sha256sum || echo "shasum -a 256")

# "linux/amd64" -> "linux-amd64"
platform_name = $(subst /,-,$(1))
# "windows/amd64" -> "dist/yenl-windows-amd64.exe"
platform_file = $(DIST_DIR)/$(BINARY)-$(call platform_name,$(1))$(if $(findstring windows,$(1)),.exe)

PLATFORM_NAMES := $(foreach p,$(PLATFORMS),$(call platform_name,$(p)))
DIST_FILES     := $(foreach p,$(PLATFORMS),$(call platform_file,$(p)))

.DEFAULT_GOAL := help
.DELETE_ON_ERROR:
.PHONY: help all build build-all test test-race cover cover-html vet fmt fmt-check tidy check run install checksums release clean

help: ## Show this help
	@echo "Usage: make <target>"
	@echo
	@awk 'BEGIN { FS = ":.*## " } /^[a-zA-Z0-9_.-]+:.*## / { printf "  %-12s %s\n", $$1, $$2 }' $(MAKEFILE_LIST)
	@echo
	@echo "Single platform (written to $(DIST_DIR)/):"
	@echo "  $(PLATFORM_NAMES)"

all: check build ## Check, then build for this machine

build: $(BIN_DIR)/$(BINARY)$(HOST_EXE) ## Build for this machine into bin/

$(BIN_DIR)/$(BINARY)$(HOST_EXE): $(GO_SOURCES)
	@mkdir -p $(BIN_DIR)
	CGO_ENABLED=0 $(GO) build $(BUILDFLAGS) -o $@ ./cmd

build-all: $(DIST_FILES) ## Cross compile for every platform into dist/

# One real target (dist/yenl-linux-arm64) and one phony alias (linux-arm64)
# per platform.
define BUILD_PLATFORM
$(call platform_file,$(1)): $(GO_SOURCES)
	@mkdir -p $(DIST_DIR)
	CGO_ENABLED=0 GOOS=$(word 1,$(subst /, ,$(1))) GOARCH=$(word 2,$(subst /, ,$(1))) $(GO) build $(BUILDFLAGS) -o $$@ ./cmd

.PHONY: $(call platform_name,$(1))
$(call platform_name,$(1)): $(call platform_file,$(1))
endef
$(foreach p,$(PLATFORMS),$(eval $(call BUILD_PLATFORM,$(p))))

test: ## Run the tests
	$(GO) test -count=1 ./... -v

test-race: ## Run the tests with the race detector (needs a C compiler)
	CGO_ENABLED=1 $(GO) test -count=1 -race ./...

cover: ## Run the tests and print total coverage
	$(GO) test -count=1 -coverpkg=./... -coverprofile=$(COVER_FILE) ./...
	@$(GO) tool cover -func=$(COVER_FILE) | tail -n 1

cover-html: cover ## Write an HTML coverage report to coverage.html
	$(GO) tool cover -html=$(COVER_FILE) -o $(COVER_HTML)
	@echo "wrote $(COVER_HTML)"

vet: ## Run go vet
	$(GO) vet ./...

fmt: ## Format the code with gofmt
	$(GO) fmt ./...

fmt-check: ## Fail if any file is not gofmt'ed
	@out="$$($(GOFMT) -l .)"; \
	if [ -n "$$out" ]; then echo "needs gofmt:"; echo "$$out"; exit 1; fi

tidy: ## Run go mod tidy
	$(GO) mod tidy

check: fmt-check vet test ## Format check, vet and tests (run before committing)

run: ## Run from source, e.g. make run ARGS="-i env.yaml -c 4096"
	$(GO) run ./cmd $(ARGS)

install: ## Install into GOBIN (or GOPATH/bin)
	CGO_ENABLED=0 $(GO) install $(BUILDFLAGS) ./cmd

checksums: build-all ## Write dist/SHA256SUMS for the cross compiled binaries
	cd $(DIST_DIR) && $(SHA256) $(notdir $(DIST_FILES)) > SHA256SUMS
	@echo "wrote $(DIST_DIR)/SHA256SUMS"

release: check checksums ## Check, cross compile and write checksums

clean: ## Remove build output and coverage files
	rm -rf $(BIN_DIR) $(DIST_DIR) $(COVER_FILE) $(COVER_HTML)
