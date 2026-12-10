GO ?= go
CARGO ?= cargo
BIN_DIR := $(CURDIR)/bin
PLUGIN_INSTALL_DIR := $(HOME)/.gemini/config/plugins/agy-computer-use

.PHONY: all build-server build-native test clean install-plugin release-archive

all: build-server build-native

build-server:
	mkdir -p $(BIN_DIR)
	cd server && $(GO) build -o $(BIN_DIR)/.agy-cu-server.tmp ./cmd/agy-cu-server
	install -m 755 $(BIN_DIR)/.agy-cu-server.tmp $(BIN_DIR)/agy-cu-server
	rm -f $(BIN_DIR)/.agy-cu-server.tmp

build-native:
	mkdir -p $(BIN_DIR)
	cd native && $(CARGO) build --release
	install -m 755 native/target/release/agy-cu-native $(BIN_DIR)/agy-cu-native

test:
	cd server && $(GO) test ./...
	cd native && $(CARGO) test

install-plugin: all
	mkdir -p $(PLUGIN_INSTALL_DIR)/bin $(PLUGIN_INSTALL_DIR)/skills/computer-use
	install -m 755 $(BIN_DIR)/agy-cu-server $(PLUGIN_INSTALL_DIR)/bin/agy-cu-server
	install -m 755 $(BIN_DIR)/agy-cu-native $(PLUGIN_INSTALL_DIR)/bin/agy-cu-native
	cp plugin/plugin.json $(PLUGIN_INSTALL_DIR)/plugin.json
	cp plugin/skills/computer-use/SKILL.md $(PLUGIN_INSTALL_DIR)/skills/computer-use/SKILL.md
	sed "s|__BIN_DIR__|$(PLUGIN_INSTALL_DIR)/bin|g" plugin/mcp_config.json > $(PLUGIN_INSTALL_DIR)/mcp_config.json
	@echo "Installed self-contained plugin to $(PLUGIN_INSTALL_DIR) (AGY_ALLOW_SELF_CONTROL=0)"

release-archive: all
	$(eval OS := $(shell uname -s | tr '[:upper:]' '[:lower:]'))
	$(eval ARCH := $(shell uname -m | sed 's/x86_64/amd64/;s/aarch64/arm64/'))
	mkdir -p dist/stage/bin dist/stage/plugin/skills/computer-use
	install -m 755 $(BIN_DIR)/agy-cu-server dist/stage/bin/agy-cu-server
	install -m 755 $(BIN_DIR)/agy-cu-native dist/stage/bin/agy-cu-native
	cp plugin/plugin.json dist/stage/plugin/plugin.json
	cp plugin/skills/computer-use/SKILL.md dist/stage/plugin/skills/computer-use/SKILL.md
	tar -czf dist/agy-computer-use-$(OS)-$(ARCH).tar.gz -C dist/stage bin plugin
	rm -rf dist/stage
	cd dist && sha256sum agy-computer-use-*.tar.gz > checksums.txt
	@echo "Built dist/agy-computer-use-$(OS)-$(ARCH).tar.gz and dist/checksums.txt"

clean:
	rm -rf $(BIN_DIR) dist native/target
