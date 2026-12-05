package decision

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/nduwork/pengupool-ai/internal/secrets"
)

// TestMain keeps every test off the real Keychain: security(1) is a file that doesn't exist.
func TestMain(m *testing.M) {
	secrets.SecurityPath = filepath.Join(os.TempDir(), "no-security-in-tests")
	os.Exit(m.Run())
}
