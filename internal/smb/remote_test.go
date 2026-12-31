package smb

import "testing"

func TestParseURL(t *testing.T) {
	tests := []struct {
		name     string
		raw      string
		host     string
		port     int
		share    string
		base     string
		user     string
		password string
		domain   string
	}{
		{"share and directory", "smb://nas.local/filme/ard", "nas.local", 445, "filme", "ard", "", "", ""},
		{"custom port", "smb://nas.local:1445/filme", "nas.local", 1445, "filme", "", "", "", ""},
		{"shorthand slashes", "//nas.local/filme/ard/serien", "nas.local", 445, "filme", "ard/serien", "", "", ""},
		{"backslashes", `smb://nas.local/filme\ard`, "nas.local", 445, "filme", "ard", "", "", ""},
		{"user and password", "smb://alice:pw@nas.local/filme/ard", "nas.local", 445, "filme", "ard", "alice", "pw", ""},
		{"domain in user", "smb://WORK;alice@nas.local/filme", "nas.local", 445, "filme", "", "alice", "", "WORK"},
		{"ipv6 host", "smb://[fe80::1]:445/filme/ard", "fe80::1", 445, "filme", "ard", "", "", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseURL(tc.raw)
			if err != nil {
				t.Fatalf("ParseURL(%q): %v", tc.raw, err)
			}
			if got.Host != tc.host || got.Port != tc.port || got.Share != tc.share || got.BasePath != tc.base ||
				got.User != tc.user || got.Password != tc.password || got.Domain != tc.domain {
				t.Fatalf("ParseURL(%q) = %+v", tc.raw, got)
			}
		})
	}
}

func TestParseURLErrors(t *testing.T) {
	for _, raw := range []string{
		"",
		"https://nas.local/filme",
		"smb:///filme",
		"smb://nas.local",
		"smb://nas.local:99999/filme",
		"smb://nas.local:abc/filme",
	} {
		if _, err := ParseURL(raw); err == nil {
			t.Errorf("ParseURL(%q) succeeded, want an error", raw)
		}
	}
}

func TestNewRemotePrefersExplicitCredentials(t *testing.T) {
	target, err := ParseURL("smb://urluser:urlpw@nas.local/share/base")
	if err != nil {
		t.Fatal(err)
	}
	remote := NewRemote(target, "explicit", "secret", "DOM")
	if remote.user != "explicit" || remote.password != "secret" || remote.domain != "DOM" {
		t.Fatalf("credentials = %q/%q/%q", remote.user, remote.password, remote.domain)
	}
	if remote.Destination() != "share/base" {
		t.Fatalf("Destination = %q", remote.Destination())
	}
	fallback := NewRemote(target, "", "", "")
	if fallback.user != "urluser" || fallback.password != "urlpw" {
		t.Fatalf("fallback credentials = %q/%q", fallback.user, fallback.password)
	}
}
