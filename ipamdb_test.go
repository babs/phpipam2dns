package main

import "testing"

// cdiff values as phpIPAM v1.9.2 writes them (rows captured from the E2E stack).
func TestChangelogFinders(t *testing.T) {
	tests := []struct{ name, cdiff, host, ip string }{
		{"add", "[details]: \r\n[hostname]. host.example\r\n[subnetId]. 10.10.1.0/24 [Customer 1] (id 3)\r\n[ip_addr]. 10.10.1.30\r\n[state]. Used\r\n[id]. 13\r\n\r\n", "host.example", "10.10.1.30"},
		{"delete", "[details]: \r\n[id]. 12\r\n[ip_addr]. 10.10.1.30\r\n[description]. / \r\n[hostname]. host.example\r\n[mac]. / \r\n", "host.example", "10.10.1.30"},
		{"delete without hostname", "[details]: \r\n[ip_addr]. 10.10.1.30\r\n[hostname]. / \r\n", "/ ", "10.10.1.30"},
	}
	for _, tt := range tests {
		h := changelogHostnameFinder.FindStringSubmatch(tt.cdiff)
		i := changelogIPFinder.FindStringSubmatch(tt.cdiff)
		if h == nil || h[1] != tt.host || i == nil || i[1] != tt.ip {
			t.Errorf("%s: hostname %q ip %q, want %q %q", tt.name, h, i, tt.host, tt.ip)
		}
	}
}

func TestRenamedFrom(t *testing.T) {
	tests := []struct{ name, cdiff, want string }{
		{"rename", "[hostname]: old.example => new.example\r\n", "old.example"},
		{"cleared", "[hostname]: old.example => NULL\r\n", "old.example"},
		{"set from empty", "[hostname]: NULL => new.example\r\n[description]: NULL => x\r\n", ""},
		{"rename after another field", "[description]: a => b\r\n[hostname]: old.example => new.example\r\n", "old.example"},
		{"hostname untouched", "[description]: a => b\r\n", ""},
		{"add diff", "[details]: \r\n[hostname]. new.example\r\n", ""},
	}
	for _, tt := range tests {
		if got := renamedFrom(tt.cdiff); got != tt.want {
			t.Errorf("%s: renamedFrom = %q, want %q", tt.name, got, tt.want)
		}
	}
}
