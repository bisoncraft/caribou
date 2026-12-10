// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

//go:build cgo

package main

import "testing"

func TestExternalURL(t *testing.T) {
	for _, tt := range []struct {
		in   string
		want string
		ok   bool
	}{
		{"https://blockchair.com/bitcoin/transaction/abc", "https://blockchair.com/bitcoin/transaction/abc", true},
		{"http://example.com/x?y=1#z", "http://example.com/x?y=1#z", true},
		{"HTTPS://Example.com/", "https://Example.com/", true},
		{"file:///etc/passwd", "", false},
		{"file://C:/Windows/System32/calc.exe", "", false},
		{`C:\Windows\System32\calc.exe`, "", false},
		{"/home/user/script.sh", "", false},
		{"javascript:alert(1)", "", false},
		{"ms-settings:", "", false},
		{"mailto:a@b.c", "", false},
		{"https:opaque", "", false},
		{"https:///no-host", "", false},
		{"", "", false},
		{"://bad", "", false},
	} {
		got, err := externalURL(tt.in)
		if (err == nil) != tt.ok {
			t.Errorf("externalURL(%q) error = %v, want ok = %v", tt.in, err, tt.ok)
			continue
		}
		if got != tt.want {
			t.Errorf("externalURL(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}
