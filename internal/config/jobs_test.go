package config

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestJobsConfigDefaults(t *testing.T) {
	cfg, err := LoadFrom(baseEnv())
	require.NoError(t, err)
	assert.False(t, cfg.IngestEnabled)
	assert.False(t, cfg.IngestAutostart)
	assert.Equal(t, 2*time.Minute, cfg.IngestPollInterval)
	assert.Equal(t, 6, cfg.IngestStartsPerMin)
	assert.Empty(t, cfg.WebhookSecret)
}

func TestJobsConfigOverridesAndValidation(t *testing.T) {
	e := baseEnv()
	e["INGEST_ENABLED"] = "true"
	e["INGEST_AUTOSTART"] = "true"
	e["INGEST_POLL_INTERVAL"] = "30s"
	e["INGEST_STARTS_PER_MIN"] = "3"
	e["WEBHOOK_SECRET"] = "0123456789abcdef"
	cfg, err := LoadFrom(e)
	require.NoError(t, err)
	assert.True(t, cfg.IngestEnabled)
	assert.True(t, cfg.IngestAutostart)
	assert.Equal(t, 30*time.Second, cfg.IngestPollInterval)
	assert.Equal(t, 3, cfg.IngestStartsPerMin)
	assert.Equal(t, "0123456789abcdef", cfg.WebhookSecret)

	e["INGEST_STARTS_PER_MIN"] = "0"
	e["WEBHOOK_SECRET"] = "short"
	_, err = LoadFrom(e)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "INGEST_STARTS_PER_MIN")
	assert.Contains(t, err.Error(), "WEBHOOK_SECRET")
	assert.NotContains(t, err.Error(), "short")

	e = baseEnv()
	e["INGEST_POLL_INTERVAL"] = "nope"
	_, err = LoadFrom(e)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "INGEST_POLL_INTERVAL")
}
