GO := /usr/local/go/bin/go
BIN := qmdx
PREFIX ?= $(HOME)/.local/bin

.PHONY: build install clean run

build:
	$(GO) fmt ./...
	$(GO) build -o $(BIN) .

install: build
	mkdir -p $(PREFIX)
	install -m 0755 $(BIN) $(PREFIX)/$(BIN)

run: build
	./$(BIN) search "what is sb"

clean:
	rm -f $(BIN)
