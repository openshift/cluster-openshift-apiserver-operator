package encryption

import (
	"os"
	"testing"

	configv1 "github.com/openshift/api/config/v1"
)

// EncryptionTypeFromEnv returns the encryption type from ENCRYPTION_PROVIDER
// (set by Makefile or OTE/CI). This is the single configuration path for e2e
// encryption provider selection.
func EncryptionTypeFromEnv(t testing.TB) configv1.EncryptionType {
	t.Helper()
	env := os.Getenv("ENCRYPTION_PROVIDER")
	if env == "" {
		t.Fatal("ENCRYPTION_PROVIDER env var is required (e.g. aescbc, aesgcm)")
	}
	return configv1.EncryptionType(env)
}
