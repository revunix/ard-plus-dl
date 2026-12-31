package cli

import (
	"path/filepath"
	"testing"

	"github.com/revunix/ard-plus-dl/internal/config"
	"github.com/revunix/ard-plus-dl/internal/secret"
	"github.com/revunix/ard-plus-dl/internal/store"
)

func TestPrefillLoadsStoredSMBSettings(t *testing.T) {
	state, err := store.Open(filepath.Join(t.TempDir(), "library.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer state.Close()
	for key, value := range map[string]string{
		store.SettingSMBURL:    "smb://nas/filme/ard",
		store.SettingSMBUser:   "alice",
		store.SettingSMBDomain: "WORK",
	} {
		if err := state.SetSetting(key, value); err != nil {
			t.Fatalf("set %s: %v", key, err)
		}
	}
	credentials := filepath.Join(t.TempDir(), "credentials")
	mainSecrets := &secret.File{Path: credentials}
	smbSecrets := &secret.File{Path: credentials, Key: "smb-password", Alias: "ARD_PLUS_SMB_PASSWORD"}
	if err := smbSecrets.Set("smb-geheim"); err != nil {
		t.Fatalf("set SMB secret: %v", err)
	}
	opts := &config.Options{}
	prefill(opts, state, mainSecrets, smbSecrets, true)
	if opts.SMBURL != "smb://nas/filme/ard" || opts.SMBUser != "alice" || opts.SMBDomain != "WORK" || opts.SMBPassword != "smb-geheim" {
		t.Fatalf("prefill = %+v", opts)
	}

	// Environment or command-line values win over the stored settings.
	envOpts := &config.Options{SMBURL: "smb://env/freigabe", SMBUser: "env-user"}
	prefill(envOpts, state, mainSecrets, smbSecrets, true)
	if envOpts.SMBURL != "smb://env/freigabe" || envOpts.SMBUser != "env-user" {
		t.Fatalf("stored values overwrote explicit ones: %+v", envOpts)
	}
}
