package main

import "testing"

// A cloud sandbox hands the service a single PORT and expects it on every
// interface; a local run keeps the loopback default so it is not exposed on the
// LAN by accident.
func TestListenAddrPrefersExplicitAddressThenPort(t *testing.T) {
	cases := []struct {
		name     string
		addr     string
		port     string
		expected string
	}{
		{name: "explicit wins", addr: ":9999", port: "3000", expected: ":9999"},
		{name: "sandbox port", addr: "", port: "3000", expected: "0.0.0.0:3000"},
		{name: "local default", addr: "", port: "", expected: "127.0.0.1:8080"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Setenv("POKER_ADDR", testCase.addr)
			t.Setenv("PORT", testCase.port)
			if got := listenAddr(); got != testCase.expected {
				t.Fatalf("listenAddr() = %q, want %q", got, testCase.expected)
			}
		})
	}
}
