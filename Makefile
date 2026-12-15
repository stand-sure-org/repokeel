BINARY := repokeel
INSTALL_DIR := $(HOME)/.local/bin
VERSION ?= 0.1.0-dev
COMMIT := $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)
LDFLAGS := -s -w -X github.com/stand-sure-org/repokeel/internal/cli.Version=$(VERSION) -X github.com/stand-sure-org/repokeel/internal/cli.Commit=$(COMMIT)
SHA256 := $(shell command -v sha256sum >/dev/null 2>&1 && echo "sha256sum" || echo "shasum -a 256")

.PHONY: build test vet install clean sha256

build:
	go build -trimpath -ldflags "$(LDFLAGS)" -o $(BINARY) ./cmd/repokeel

test:
	go test -race -count=1 ./...

vet:
	go vet ./...

install: build
	mkdir -p "$(INSTALL_DIR)"
	install -m 0755 $(BINARY) "$(INSTALL_DIR)/$(BINARY)"
	$(SHA256) "$(INSTALL_DIR)/$(BINARY)"

sha256: build
	$(SHA256) $(BINARY)

clean:
	rm -f $(BINARY) coverage.out
