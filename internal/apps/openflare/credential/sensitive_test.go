// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package credential

import (
	"strings"
	"testing"

	"github.com/Rain-kl/OpenFlare/internal/infra/config"
)

func TestSealAndOpenSensitiveValue(t *testing.T) {
	previous := config.Config.App.SessionSecret
	config.Config.App.SessionSecret = "cloudflare-pointing-test-secret"
	t.Cleanup(func() { config.Config.App.SessionSecret = previous })

	sealed, err := Seal(`{"api_token":"secret-token"}`)
	if err != nil {
		t.Fatalf("Seal() error = %v", err)
	}
	if !strings.HasPrefix(sealed, Prefix) {
		t.Fatalf("Seal() = %q, want prefix %q", sealed, Prefix)
	}
	if strings.Contains(sealed, "secret-token") {
		t.Fatalf("Seal() = %q, want token redacted", sealed)
	}

	opened, err := Open(sealed)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	if want := `{"api_token":"secret-token"}`; opened != want {
		t.Errorf("Open(Seal(value)) = %q, want %q", opened, want)
	}
}

func TestSealWithoutSessionSecretRejectsNewCredentials(t *testing.T) {
	previous := config.Config.App.SessionSecret
	config.Config.App.SessionSecret = ""
	t.Cleanup(func() { config.Config.App.SessionSecret = previous })

	if sealed, err := Seal("credential value"); err == nil || sealed != "" {
		t.Fatal("expected encryption to fail with no session secret")
	}
}

func TestOpenEncryptedValueRequiresSessionSecret(t *testing.T) {
	previous := config.Config.App.SessionSecret
	config.Config.App.SessionSecret = "cloudflare-pointing-test-secret"
	sealed, err := Seal("secret")
	if err != nil {
		t.Fatalf("Seal() error = %v", err)
	}

	config.Config.App.SessionSecret = ""
	t.Cleanup(func() { config.Config.App.SessionSecret = previous })
	if _, err := Open(sealed); err == nil {
		t.Fatal("Open(encrypted) error = nil, want missing session secret error")
	}
}
