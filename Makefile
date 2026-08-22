BINARY  = terraform-provider-tres
VERSION ?= 0.1.0
OS_ARCH = $(shell go env GOOS)_$(shell go env GOARCH)
PLUGIN_DIR = ~/.terraform.d/plugins/registry.terraform.io/tresteknoloji/tres/$(VERSION)/$(OS_ARCH)

.PHONY: tidy build install test docs

tidy:
	go mod tidy

build:
	go build -o $(BINARY)

# Yerel geliştirme kurulumu — Terraform bu dizinden bulur (registry gerekmez).
install: build
	mkdir -p $(PLUGIN_DIR)
	cp $(BINARY) $(PLUGIN_DIR)/

test:
	go test ./...

# tfplugindocs ile docs/ üretir (registry için).
docs:
	go run github.com/hashicorp/terraform-plugin-docs/cmd/tfplugindocs generate
