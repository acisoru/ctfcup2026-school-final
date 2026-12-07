package main

import "testing"

func TestAPIEndpoint(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{"192.168.100.171", "https://192.168.100.171:6443"},
		{"aquaflux.example", "https://aquaflux.example:6443"},
		{"192.168.100.171:7443", "https://192.168.100.171:7443"},
		{"https://192.168.100.171", "https://192.168.100.171:6443"},
		{"https://192.168.100.171:443", "https://192.168.100.171:443"},
		{"::1", "https://[::1]:6443"},
		{"[::1]", "https://[::1]:6443"},
		{"[::1]:7443", "https://[::1]:7443"},
		{"https://[::1]", "https://[::1]:6443"},
	} {
		t.Run(tc.input, func(t *testing.T) {
			if got := apiEndpoint(tc.input); got != tc.want {
				t.Fatalf("apiEndpoint(%q) = %q; want %q", tc.input, got, tc.want)
			}
			if c, err := connect(tc.input); err != nil {
				t.Fatal(err)
			} else {
				c.Close()
			}
		})
	}
}

func TestConnectRejectsInvalidOrigins(t *testing.T) {
	for _, input := range []string{
		"http://aquaflux.example", "https://user:pass@aquaflux.example",
		"https://aquaflux.example/path", "https://aquaflux.example?query=1",
		"https://aquaflux.example#fragment", "https://aquaflux.example:bad", "",
	} {
		t.Run(input, func(t *testing.T) {
			if c, err := connect(input); err == nil {
				c.Close()
				t.Fatalf("connect(%q) accepted invalid origin", input)
			}
		})
	}
}
