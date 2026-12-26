package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestOIDCConfigLoadAndValidate(t *testing.T) {
	t.Parallel()
	secretPath := filepath.Join(t.TempDir(), "oidc_secret")
	if err := os.WriteFile(secretPath, []byte("  test-oidc-secret \n"), 0o600); err != nil {
		t.Fatal(err)
	}

	env := map[string]string{
		"PLATFORM_PUBLIC_URL":              "https://music.kadirca.com",
		"PLATFORM_OIDC_ENABLED":            "true",
		"PLATFORM_OIDC_ISSUER":             "https://id.kadirca.com/",
		"PLATFORM_OIDC_CLIENT_ID":          "amdl",
		"PLATFORM_OIDC_CLIENT_SECRET_FILE": secretPath,
		"PLATFORM_OIDC_OWNER_SUB_FILE":     "/run/secrets/platform_oidc_owner_sub",
	}
	cfg, err := loadFrom(func(k string) string { return env[k] })
	if err != nil {
		t.Fatalf("loadFrom: %v", err)
	}
	if !cfg.OIDCEnabled || cfg.OIDCIssuer != "https://id.kadirca.com" || cfg.OIDCClientID != "amdl" {
		t.Fatalf("unexpected OIDC config: %+v", cfg)
	}
	if cfg.OIDCClientSecret != "test-oidc-secret" {
		t.Fatalf("secret trimming failed")
	}
	if cfg.OIDCRedirectURL != "https://music.kadirca.com/auth/oidc/callback" {
		t.Fatalf("default redirect url = %q", cfg.OIDCRedirectURL)
	}

	// Missing secret must fail validation when OIDC is enabled.
	delete(env, "PLATFORM_OIDC_CLIENT_SECRET_FILE")
	if _, err := loadFrom(func(k string) string { return env[k] }); err == nil {
		t.Fatal("expected error when OIDC enabled without client secret")
	}
}
