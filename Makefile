BINARY  = terraform-provider-tres
VERSION ?= 0.1.0
OS_ARCH = $(shell go env GOOS)_$(shell go env GOARCH)
PLUGIN_DIR = ~/.terraform.d/plugins/registry.terraform.io/tresteknoloji/tres/$(VERSION)/$(OS_ARCH)

.PHONY: tidy build install test docs

tidy:
	go mod tidy

build:
	go build -o $(BINARY)

# Local dev install — Terraform finds the plugin here (no registry needed).
install: build
	mkdir -p $(PLUGIN_DIR)
	cp $(BINARY) $(PLUGIN_DIR)/

test:
	go test ./...

# Generate docs/ with tfplugindocs (for the registry). Version pinned for reproducibility.
docs:
	go run github.com/hashicorp/terraform-plugin-docs/cmd/tfplugindocs@v0.25.0 generate
