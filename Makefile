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
OUTDIR = bin

.PHONY: all build install test clean

all: build

build:
	mkdir -p $(OUTDIR)
	go build -o $(OUTDIR)/$(BINARY) .

install: build
	mkdir -p $(BINDIR)
	cp $(OUTDIR)/$(BINARY) $(BINDIR)/$(BINARY)

test:
	go test ./...

clean:
	rm -rf $(OUTDIR)