package main

import (
	"errors"
	"testing"
)

func TestReverse4(t *testing.T) {
	if got := Reverse4("192.0.2.10"); got != "10.2.0.192.in-addr.arpa." {
		t.Errorf("Reverse4 = %q", got)
	}
}

func TestGetServerConfigForHostname(t *testing.T) {
	u := new(NSUpdater).Init(Config{
		Forward: map[string]ServerDefinition{
			"example.com.":     {Server: "parent"},
			"sub.example.com.": {Server: "child"},
		},
		Reverse: map[string]ServerDefinition{
			"2.0.192.in-addr.arpa.": {Server: "rev"},
		},
	})
	tests := []struct{ host, server, zone string }{
		{"a.example.com.", "parent", "example.com."},
		{"a.sub.example.com.", "child", "sub.example.com."},
		{"10.2.0.192.in-addr.arpa.", "rev", "2.0.192.in-addr.arpa."},
		// A suffix match must start on a label boundary.
		{"a.notexample.com.", "", ""},
		{"example.com.", "", ""},
	}
	for _, tt := range tests {
		def, zone, err := u.GetServerConfigForHostname(tt.host)
		if tt.server == "" {
			if err == nil {
				t.Errorf("%s: got zone %q, want an error", tt.host, zone)
			}
			continue
		}
		if err != nil || def.Server != tt.server || zone != tt.zone {
			t.Errorf("%s: got %v %q %v, want %s %s", tt.host, def, zone, err, tt.server, tt.zone)
		}
	}
}

func TestFirstErr(t *testing.T) {
	e1, e2 := errors.New("1"), errors.New("2")
	if firstErr() != nil || firstErr(nil, nil) != nil {
		t.Error("nil errors not nil")
	}
	if firstErr(nil, e1, e2) != e1 {
		t.Error("not the first error")
	}
}
