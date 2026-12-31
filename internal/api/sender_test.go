package api

import "testing"

func TestWhereARequestCameFrom(t *testing.T) {
	for _, test := range []struct{ forwarded, remote, want string }{
		{"", "203.0.113.7:4711", "203.0.113.7/32"},
		{"203.0.113.7", "10.42.0.9:4711", "203.0.113.7/32"},
		{"203.0.113.7, 10.42.0.1", "10.42.0.9:4711", "203.0.113.7/32"},
		{"::ffff:203.0.113.7", "", "203.0.113.7/32"},
		{"", "[2001:db8::7%eth0]:4711", "2001:db8::7/128"},
		{"nonsense", "203.0.113.7:4711", "203.0.113.7/32"},
		{"", "nonsense", ""},
	} {
		if got := sender(test.forwarded, test.remote); got != test.want {
			t.Errorf("%q from %q: %q", test.forwarded, test.remote, got)
		}
	}
}
