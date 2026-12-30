package main

import (
	"net"
	"testing"
)

func TestInheritedListener(t *testing.T) {
	for addr, ok := range map[string]bool{
		"127.0.0.1:0": true, "0.0.0.0:0": false,
	} {
		orig, err := net.Listen("tcp4", addr)
		if err != nil {
			t.Fatal(err)
		}
		defer orig.Close()
		f, err := orig.(*net.TCPListener).File()
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		ln, err := inheritedListener(f, "")
		if (err == nil) != ok {
			t.Errorf("%s: err = %v", addr, err)
		}
		if ln != nil {
			ln.Close()
		}
	}
}
