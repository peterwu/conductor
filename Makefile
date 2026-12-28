# conductor — build and deploy the conductor binary.
#
# Default install location is the per-user ~/.local/bin. Once the
# project matures and a system-wide install is appropriate, use:
#
#	make install PREFIX=/usr/local
#
# (add sudo if your /usr/local/bin is not user-writable)

PREFIX ?= $(HOME)/.local
BINDIR  = $(PREFIX)/bin

BINARY = conductor

.PHONY: all build install test clean

all: build

build:
	go build -o $(BINARY) .

install: build
	mkdir -p $(BINDIR)
	cp $(BINARY) $(BINDIR)/$(BINARY)

test:
	go test ./...

clean:
	rm -f $(BINARY)