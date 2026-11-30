package main

import "testing"

func TestConfigParseQualifiesNames(t *testing.T) {
	c := new(Config).parse([]byte(`
dsn: u:p@tcp(db)/phpipam
forward zones:
  example.com:
    server: 192.0.2.53
    keyname: key
  example.org.:
    server: 192.0.2.54
    keyname: key.
reverse zones:
  2.0.192.in-addr.arpa:
    server: 192.0.2.53
    keyname: key
`))
	if c.DSN != "u:p@tcp(db)/phpipam" {
		t.Errorf("dsn = %q", c.DSN)
	}
	for _, zones := range []map[string]ServerDefinition{c.Forward, c.Reverse} {
		for name, def := range zones {
			if name[len(name)-1] != '.' || def.KeyName != "key." {
				t.Errorf("zone %q keyname %q not fully qualified", name, def.KeyName)
			}
		}
	}
	if len(c.Forward) != 2 || c.Forward["example.com."].Server != "192.0.2.53" || c.Forward["example.org."].Server != "192.0.2.54" {
		t.Errorf("forward = %+v", c.Forward)
	}
	if c.Reverse["2.0.192.in-addr.arpa."].Server != "192.0.2.53" {
		t.Errorf("reverse = %+v", c.Reverse)
	}
}
