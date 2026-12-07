package config

import "testing"

// A backup exported from an install that finished first-run setup must carry
// that state through export and restore, so the restored install is treated
// as an existing user. A backup from an unfinished install must not.
func TestBackupCarriesSetupCompleted(t *testing.T) {
	cfg := &Config{
		Host:            "127.0.0.1",
		Port:            "8399",
		DefaultModel:    "gemini-3.8-flash",
		ActiveProviders: []string{"aistudio"},
		SetupCompleted:  true,
		Providers: []ProviderConfig{
			{Name: "aistudio", Type: "google_ai_studio", Models: []string{"gemini-3.8-flash"}},
		},
	}

	raw, _, err := ExportEncryptedBackup(cfg, "", false)
	if err != nil {
		t.Fatalf("export: %v", err)
	}
	_, payload, err := ParseAndDecryptBackup(raw, "")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if !payload.SetupCompleted {
		t.Fatal("payload lost setup_completed")
	}
	merged, err := MergeImportedConfig(&Config{}, payload, "merge", false)
	if err != nil {
		t.Fatalf("merge: %v", err)
	}
	if !merged.SetupCompleted {
		t.Fatal("merged config lost setup_completed")
	}

	cfg.SetupCompleted = false
	raw2, _, err := ExportEncryptedBackup(cfg, "", false)
	if err != nil {
		t.Fatalf("export unfinished: %v", err)
	}
	_, payload2, err := ParseAndDecryptBackup(raw2, "")
	if err != nil {
		t.Fatalf("parse unfinished: %v", err)
	}
	merged2, err := MergeImportedConfig(&Config{}, payload2, "replace", false)
	if err != nil {
		t.Fatalf("merge unfinished: %v", err)
	}
	if merged2.SetupCompleted {
		t.Fatal("unfinished backup must not mark setup completed")
	}
}
