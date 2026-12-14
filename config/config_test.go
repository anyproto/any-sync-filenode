package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/anyproto/any-sync/auth"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConfig_Auth(t *testing.T) {
	t.Run("defaults when omitted", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "config.yml")
		require.NoError(t, os.WriteFile(path, []byte("defaultLimit: 1024\n"), 0o600))

		c, err := NewFromFile(path)
		require.NoError(t, err)
		assert.Equal(t, auth.Config{}, c.GetAuth())
	})

	t.Run("unmarshals auth section", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "config.yml")
		body := "auth:\n  enforced: true\n  maxReceiptPeriod: 12h\n"
		require.NoError(t, os.WriteFile(path, []byte(body), 0o600))

		c, err := NewFromFile(path)
		require.NoError(t, err)
		assert.Equal(t, auth.Config{
			Enforced:         true,
			MaxReceiptPeriod: 12 * time.Hour,
		}, c.GetAuth())
	})
}
