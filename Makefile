GO ?= go
BIN_DIR ?= dist/bin

.PHONY: all build test vet fmt clean console imgservice upgrader guesttool network tci

all: test build

build:
	@mkdir -p $(BIN_DIR)
	$(GO) build -trimpath -o $(BIN_DIR)/otci-console ./cmd/otci-console
	$(GO) build -trimpath -o $(BIN_DIR)/otci-imgservice ./cmd/otci-imgservice
	$(GO) build -trimpath -o $(BIN_DIR)/otci-upgrader ./cmd/otci-upgrader
	$(GO) build -trimpath -o $(BIN_DIR)/otci-guesttool ./cmd/otci-guesttool
	$(GO) build -trimpath -o $(BIN_DIR)/otci-network ./cmd/otci-network
	$(GO) build -trimpath -o $(BIN_DIR)/otci-tci ./cmd/otci-tci

test:
	$(GO) test ./... -count=1

vet:
	$(GO) vet ./...

fmt:
	gofmt -w cmd internal

console:
	$(GO) build -trimpath -o $(BIN_DIR)/otci-console ./cmd/otci-console

imgservice:
	$(GO) build -trimpath -o $(BIN_DIR)/otci-imgservice ./cmd/otci-imgservice

upgrader:
	$(GO) build -trimpath -o $(BIN_DIR)/otci-upgrader ./cmd/otci-upgrader

guesttool:
	$(GO) build -trimpath -o $(BIN_DIR)/otci-guesttool ./cmd/otci-guesttool

network:
	$(GO) build -trimpath -o $(BIN_DIR)/otci-network ./cmd/otci-network

tci:
	$(GO) build -trimpath -o $(BIN_DIR)/otci-tci ./cmd/otci-tci

clean:
	rm -rf $(BIN_DIR) build/.out
