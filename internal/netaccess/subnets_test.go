package netaccess

import "testing"

func TestSubnetPolicy(t *testing.T) {
	p, err := Parse([]string{" 198.51.100.10/24 ", "2001:db8::/32", "fe80::/10"})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		remote  string
		allowed bool
	}{
		{"198.51.100.1:1", true}, {"[::ffff:198.51.100.2]:1", true}, {"[2001:db8::1]:1", true}, {"[fe80::1%eth0]:1", true},
		{"198.51.101.1:1", false}, {"127.0.0.1:1", false}, {"[::1]:1", false}, {"bad", false}, {"host:1", false},
	} {
		if p.Allows(tc.remote) != tc.allowed {
			t.Fatalf("peer %s", tc.remote)
		}
	}
	for _, bad := range []string{"", "198.51.100.1", "198.51.100.0/33", "::/129", "::ffff:198.51.100.0/120"} {
		if _, err := Parse([]string{bad}); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
	all, err := Parse(nil)
	if err != nil || !all.Allows("198.51.100.1:1") || !all.Allows("[::1]:1") {
		t.Fatal("empty list must allow all peers")
	}
}
