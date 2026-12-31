package config

import "testing"

func TestParseArgsSMBFlags(t *testing.T) {
	o, err := ParseArgs([]string{
		"--smb", "smb://nas/share/ard",
		"--smb-user", "alice",
		"--smb-password", "pw",
		"--smb-domain", "WORK",
		"https://www.ardplus.de/details/foo",
	})
	if err != nil {
		t.Fatalf("ParseArgs: %v", err)
	}
	if o.SMBURL != "smb://nas/share/ard" || o.SMBUser != "alice" || o.SMBPassword != "pw" ||
		o.SMBDomain != "WORK" || o.URL != "https://www.ardplus.de/details/foo" {
		t.Fatalf("got %+v", o)
	}
}

func TestParseArgsSMBErrors(t *testing.T) {
	for _, args := range [][]string{
		{"--smb"},
		{"--smb", "--automatic", "https://www.ardplus.de/details/foo"},
		{"--smb-user"},
		{"--smb-password"},
		{"--smb-domain"},
	} {
		if _, err := ParseArgs(args); err == nil {
			t.Errorf("ParseArgs(%q) succeeded, want error", args)
		}
	}
}

func TestResolveSMB(t *testing.T) {
	env := envFrom(map[string]string{
		"ARD_PLUS_SMB_URL":      "smb://nas/share/ard",
		"ARD_PLUS_SMB_USER":     "env-user",
		"ARD_PLUS_SMB_PASSWORD": "env-pw",
		"ARD_PLUS_SMB_DOMAIN":   "ENVDOM",
	})
	o := &Options{}
	ResolveSMB(o, env)
	if o.SMBURL != "smb://nas/share/ard" || o.SMBUser != "env-user" || o.SMBPassword != "env-pw" || o.SMBDomain != "ENVDOM" {
		t.Fatalf("got %+v", o)
	}

	explicit := &Options{SMBURL: "smb://other/share", SMBUser: "cli-user", SMBPassword: "cli-pw", SMBDomain: "CLIDOM"}
	ResolveSMB(explicit, env)
	if explicit.SMBURL != "smb://other/share" || explicit.SMBUser != "cli-user" ||
		explicit.SMBPassword != "cli-pw" || explicit.SMBDomain != "CLIDOM" {
		t.Fatalf("explicit values overwritten: %+v", explicit)
	}
}
