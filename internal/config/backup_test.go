package config

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestExportAndDecryptBackupWithSecrets(t *testing.T) {
	cfg := &Config{
		Host:            "127.0.0.1",
		Port:            "8399",
		ProxyURL:        "http://127.0.0.1:7890",
		APIKey:          "gw-master-secret-999",
		DefaultModel:    "gemini-4-carbon",
		ActiveProviders: []string{"openai", "gcp"},
		AffinityPolicy:  "sticky",
		AllowLAN:        false,
		AutoFallback:    BoolPtr(true),
		VerboseLogging:  true,
		MinimizeToTray:  BoolPtr(false),
		Providers: []ProviderConfig{
			{
				Name:     "openai",
				Label:    "OpenAI Main",
				Type:     "openai_compatible",
				AuthType: "api_key",
				BaseURL:  "https://api.openai.com/v1",
				APIKey:   "sk-proj-very-secret-key",
				Models:   []string{"gpt-5", "gpt-5-mini"},
			},
			{
				Name:            "gcp",
				Type:            "gcp_vertex_ai",
				AuthType:        "credentials_json",
				ProjectID:       "demo-project",
				Location:        "us-central1",
				CredentialsJSON: `{"type":"service_account","private_key":"secret-pem"}`,
				Models:          []string{"gemini-4-carbon"},
			},
		},
	}

	raw, env, err := ExportEncryptedBackup(cfg, "pass-1234", true)
	if err != nil {
		t.Fatalf("ExportEncryptedBackup failed: %v", err)
	}
	if env.Format != BackupFormat || env.Version != BackupVersion {
		t.Fatalf("unexpected format/version: %+v", env)
	}
	if !env.Encrypted || !env.IncludeSecrets {
		t.Fatalf("expected encrypted=true and include_secrets=true, got %+v", env)
	}
	if env.KDF != "pbkdf2-sha256" || env.Iterations != BackupPBKDF2Iterations || env.Cipher != "aes-256-gcm" {
		t.Fatalf("unexpected crypto metadata: %+v", env)
	}
	if env.Payload != nil {
		t.Fatal("expected nil plaintext payload when encrypted")
	}
	rawStr := string(raw)
	for _, secret := range []string{"gw-master-secret-999", "sk-proj-very-secret-key", "secret-pem"} {
		if strings.Contains(rawStr, secret) {
			t.Fatalf("raw encrypted backup leaked secret %q", secret)
		}
	}

	// Missing passphrase
	if _, _, err := ParseAndDecryptBackup(raw, ""); !errors.Is(err, ErrPassphraseRequired) {
		t.Fatalf("expected ErrPassphraseRequired, got %v", err)
	}

	// Wrong passphrase
	if _, _, err := ParseAndDecryptBackup(raw, "wrong-pass"); !errors.Is(err, ErrWrongPassphrase) {
		t.Fatalf("expected ErrWrongPassphrase, got %v", err)
	}

	// Valid decrypt round-trip
	parsedEnv, payload, err := ParseAndDecryptBackup(raw, "pass-1234")
	if err != nil {
		t.Fatalf("ParseAndDecryptBackup failed: %v", err)
	}
	if !parsedEnv.Encrypted || !parsedEnv.IncludeSecrets {
		t.Fatalf("unexpected parsed envelope: %+v", parsedEnv)
	}
	if payload.APIKey != cfg.APIKey || payload.DefaultModel != cfg.DefaultModel {
		t.Fatalf("payload scalar mismatch: %+v", payload)
	}
	if len(payload.Providers) != 2 {
		t.Fatalf("expected 2 providers, got %d", len(payload.Providers))
	}
	if payload.Providers[0].APIKey != "sk-proj-very-secret-key" {
		t.Fatalf("provider 0 APIKey mismatch: %q", payload.Providers[0].APIKey)
	}
	if payload.Providers[1].CredentialsJSON != cfg.Providers[1].CredentialsJSON {
		t.Fatalf("provider 1 CredentialsJSON mismatch: %q", payload.Providers[1].CredentialsJSON)
	}
	if payload.AutoFallback == nil || !*payload.AutoFallback {
		t.Fatalf("expected AutoFallback=true, got %v", payload.AutoFallback)
	}
	if payload.MinimizeToTray == nil || *payload.MinimizeToTray {
		t.Fatalf("expected MinimizeToTray=false, got %v", payload.MinimizeToTray)
	}
}

func TestExportBackupWithoutSecretsPlaintextAndEncrypted(t *testing.T) {
	cfg := &Config{
		Host:            "127.0.0.1",
		Port:            "8399",
		APIKey:          "gw-secret",
		DefaultModel:    "gpt-5",
		ActiveProviders: []string{"openai"},
		Providers: []ProviderConfig{
			{
				Name:            "openai",
				Type:            "openai_compatible",
				APIKey:          "sk-secret",
				CredentialsJSON: `{"secret":"yes"}`,
				Models:          []string{"gpt-5"},
			},
		},
	}

	// Including secrets requires >= 4 char passphrase
	if _, _, err := ExportEncryptedBackup(cfg, "123", true); err == nil {
		t.Fatal("expected error for short passphrase when includeSecrets=true")
	}
	if _, _, err := ExportEncryptedBackup(cfg, "   ", true); err == nil {
		t.Fatal("expected error for blank passphrase when includeSecrets=true")
	}

	// Plaintext export (--no-keys equivalent)
	plainRaw, plainEnv, err := ExportEncryptedBackup(cfg, "", false)
	if err != nil {
		t.Fatalf("plaintext export failed: %v", err)
	}
	if plainEnv.Encrypted || plainEnv.IncludeSecrets || plainEnv.Payload == nil {
		t.Fatalf("unexpected plaintext envelope: %+v", plainEnv)
	}
	for _, secret := range []string{"gw-secret", "sk-secret", `{"secret":"yes"}`} {
		if strings.Contains(string(plainRaw), secret) {
			t.Fatalf("plaintext no-secrets export leaked %q", secret)
		}
	}
	_, plainPayload, err := ParseAndDecryptBackup(plainRaw, "")
	if err != nil {
		t.Fatalf("parse plaintext backup failed: %v", err)
	}
	if len(plainPayload.Providers) != 1 || plainPayload.Providers[0].APIKey != "" || plainPayload.Providers[0].CredentialsJSON != "" {
		t.Fatalf("expected stripped secrets in plaintext payload, got %+v", plainPayload.Providers)
	}

	// Encrypted export without secrets
	encRaw, encEnv, err := ExportEncryptedBackup(cfg, "no-secrets-pass", false)
	if err != nil {
		t.Fatalf("encrypted no-secrets export failed: %v", err)
	}
	if !encEnv.Encrypted || encEnv.IncludeSecrets || encEnv.Payload != nil {
		t.Fatalf("unexpected encrypted no-secrets envelope: %+v", encEnv)
	}
	_, encPayload, err := ParseAndDecryptBackup(encRaw, "no-secrets-pass")
	if err != nil {
		t.Fatalf("decrypt no-secrets backup failed: %v", err)
	}
	if encPayload.APIKey != "" || encPayload.Providers[0].APIKey != "" || encPayload.Providers[0].CredentialsJSON != "" {
		t.Fatalf("expected stripped secrets in encrypted payload, got %+v", encPayload)
	}
}

func TestParseBackupValidationErrors(t *testing.T) {
	badFormat, _ := json.Marshal(BackupEnvelope{Format: "other", Version: BackupVersion})
	if _, _, err := ParseAndDecryptBackup(badFormat, ""); !errors.Is(err, ErrInvalidBackup) {
		t.Fatalf("expected ErrInvalidBackup for format, got %v", err)
	}

	badVersion, _ := json.Marshal(BackupEnvelope{Format: BackupFormat, Version: 99})
	if _, _, err := ParseAndDecryptBackup(badVersion, ""); !errors.Is(err, ErrInvalidBackup) {
		t.Fatalf("expected ErrInvalidBackup for version, got %v", err)
	}

	badIter, _ := json.Marshal(BackupEnvelope{
		Format:     BackupFormat,
		Version:    BackupVersion,
		Encrypted:  true,
		KDF:        "pbkdf2-sha256",
		Cipher:     "aes-256-gcm",
		Iterations: 100,
	})
	if _, _, err := ParseAndDecryptBackup(badIter, "pass1234"); !errors.Is(err, ErrInvalidBackup) {
		t.Fatalf("expected ErrInvalidBackup for low iterations, got %v", err)
	}
}

func TestMergeImportedConfigModesAndDeviceSettings(t *testing.T) {
	current := &Config{
		Host:            "127.0.0.1",
		Port:            "8399",
		ProxyURL:        "http://127.0.0.1:7890",
		APIKey:          "local-gw-key",
		DefaultModel:    "local-default",
		ActiveProviders: []string{"openai", "local-only"},
		AffinityPolicy:  "sticky",
		AllowLAN:        false,
		AutoFallback:    BoolPtr(true),
		VerboseLogging:  false,
		MinimizeToTray:  BoolPtr(true),
		Providers: []ProviderConfig{
			{
				Name:     "openai",
				Type:     "openai_compatible",
				AuthType: "api_key",
				APIKey:   "sk-local-openai",
				Models:   []string{"gpt-4.1"},
			},
			{
				Name:            "local-only",
				Type:            "gcp_vertex_ai",
				AuthType:        "credentials_json",
				CredentialsJSON: `{"local":"creds"}`,
				Models:          []string{"gemini-2.5-flash"},
			},
		},
	}

	// Stripped backup (!includeSecrets) updating openai models + adding anthropic
	importedStripped := &BackupPayload{
		Host:            "0.0.0.0",
		Port:            "9999",
		ProxyURL:        "http://10.0.0.2:8080",
		APIKey:          "",
		DefaultModel:    "",
		ActiveProviders: []string{"anthropic", "openai"},
		AffinityPolicy:  "round_robin",
		AllowLAN:        false,
		AutoFallback:    BoolPtr(false),
		VerboseLogging:  true,
		MinimizeToTray:  BoolPtr(false),
		Providers: []ProviderConfig{
			{
				Name:     "openai",
				Type:     "openai_compatible",
				AuthType: "api_key",
				APIKey:   "",
				Models:   []string{"gpt-5", "gpt-5-mini"},
			},
			{
				Name:   "anthropic",
				Type:   "anthropic",
				APIKey: "",
				Models: []string{"claude-sonnet-4"},
			},
		},
	}

	// 1. Merge mode without device settings
	merged, err := MergeImportedConfig(current, importedStripped, "merge", false)
	if err != nil {
		t.Fatalf("MergeImportedConfig merge failed: %v", err)
	}
	if merged.Host != "127.0.0.1" || merged.Port != "8399" || merged.ProxyURL != "http://127.0.0.1:7890" || merged.AllowLAN {
		t.Fatalf("merge should not overwrite device settings when applyDeviceSettings=false: %+v", merged)
	}
	if merged.APIKey != "local-gw-key" {
		t.Fatalf("expected local gateway APIKey preserved, got %q", merged.APIKey)
	}
	if merged.DefaultModel != "local-default" {
		t.Fatalf("expected current DefaultModel kept when imported is empty, got %q", merged.DefaultModel)
	}
	if merged.AffinityPolicy != "round_robin" {
		t.Fatalf("expected AffinityPolicy updated to round_robin, got %q", merged.AffinityPolicy)
	}
	if len(merged.Providers) != 3 {
		t.Fatalf("expected 3 providers after merge, got %d", len(merged.Providers))
	}
	if merged.Providers[0].APIKey != "sk-local-openai" {
		t.Fatalf("expected existing local provider APIKey preserved on stripped import, got %q", merged.Providers[0].APIKey)
	}
	if len(merged.Providers[0].Models) != 2 || merged.Providers[0].Models[0] != "gpt-5" {
		t.Fatalf("expected provider models updated, got %v", merged.Providers[0].Models)
	}
	wantActive := []string{"openai", "local-only", "anthropic"}
	if len(merged.ActiveProviders) != len(wantActive) {
		t.Fatalf("expected active providers %v, got %v", wantActive, merged.ActiveProviders)
	}
	for i := range wantActive {
		if merged.ActiveProviders[i] != wantActive[i] {
			t.Fatalf("active provider[%d] = %q, want %q", i, merged.ActiveProviders[i], wantActive[i])
		}
	}

	// 2. Replace mode with applyDeviceSettings=true (tests AllowLAN=false + Host=0.0.0.0 normalization)
	importedWithSecrets := &BackupPayload{
		Host:            "0.0.0.0",
		Port:            "9999",
		ProxyURL:        "http://10.0.0.2:8080",
		APIKey:          "imported-gw-key",
		DefaultModel:    "claude-sonnet-4",
		ActiveProviders: []string{"anthropic"},
		AffinityPolicy:  "sticky",
		AllowLAN:        false,
		AutoFallback:    BoolPtr(false),
		VerboseLogging:  true,
		MinimizeToTray:  BoolPtr(false),
		Providers: []ProviderConfig{
			{
				Name:   "anthropic",
				Type:   "anthropic",
				APIKey: "sk-ant-new",
				Models: []string{"claude-sonnet-4"},
			},
		},
	}
	replaced, err := MergeImportedConfig(current, importedWithSecrets, "replace", true)
	if err != nil {
		t.Fatalf("MergeImportedConfig replace failed: %v", err)
	}
	if replaced.Host != "127.0.0.1" {
		t.Fatalf("expected Host reset to 127.0.0.1 when AllowLAN=false, got %q", replaced.Host)
	}
	if replaced.Port != "9999" || replaced.ProxyURL != "http://10.0.0.2:8080" {
		t.Fatalf("expected device settings applied, got port=%q proxy=%q", replaced.Port, replaced.ProxyURL)
	}
	if replaced.APIKey != "imported-gw-key" || replaced.DefaultModel != "claude-sonnet-4" {
		t.Fatalf("unexpected replaced scalar fields: %+v", replaced)
	}
	if len(replaced.Providers) != 1 || replaced.Providers[0].Name != "anthropic" || replaced.Providers[0].APIKey != "sk-ant-new" {
		t.Fatalf("unexpected replaced providers: %+v", replaced.Providers)
	}
	if replaced.IsAutoFallbackEnabled() || !replaced.VerboseLogging || replaced.IsMinimizeToTrayEnabled() {
		t.Fatalf("unexpected replaced flags: fallback=%v verbose=%v tray=%v", replaced.IsAutoFallbackEnabled(), replaced.VerboseLogging, replaced.IsMinimizeToTrayEnabled())
	}

	// 3. Invalid mode
	if _, err := MergeImportedConfig(current, importedWithSecrets, "invalid", false); err == nil {
		t.Fatal("expected error for invalid mode")
	}
}
