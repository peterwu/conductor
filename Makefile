# conductor — build and deploy the conductor binary.
#
# Default install location is the system-wide /usr/local/bin, which
# needs sudo:
#
#	sudo make install
#
# For a per-user install instead (no sudo needed):
#
#	make install PREFIX=$(HOME)/.local

PREFIX ?= /usr/local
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