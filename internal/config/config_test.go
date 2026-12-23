package config

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func baseEnv() map[string]string {
	return map[string]string{
		"DATABASE_URL": "postgres://ndr:ndr@localhost:5432/ndr?sslmode=disable",
		"APP_SECRET":   strings.Repeat("x", 32),
	}
}

func TestLoadDefaults(t *testing.T) {
	cfg, err := LoadFrom(baseEnv())
	require.NoError(t, err)

	assert.Equal(t, ":8080", cfg.HTTPAddr)
	assert.False(t, cfg.EvalHooks)
	assert.Equal(t, "https://d2fx6o52qv8n2b.cloudfront.net", cfg.TMSBaseURL)
	assert.Equal(t, 24, cfg.TMSRPM)
	assert.Equal(t, 25*time.Second, cfg.TurnDeadline)
	assert.Equal(t, LLMModeFallback, cfg.LLMMode)
	assert.Equal(t, 2*time.Hour, cfg.ReminderDelay)
	assert.Equal(t, 4*time.Hour, cfg.HandoffDelay)
	assert.Equal(t, "08:00-21:00", cfg.ContactWindow.String())
	assert.Equal(t, "off", cfg.Chaos)
	assert.Equal(t, "info", cfg.LogLevel)
	assert.False(t, cfg.LLMEnabled())
	assert.NotEmpty(t, cfg.Warnings())
}

func TestLoadOverrides(t *testing.T) {
	e := baseEnv()
	e["EVAL_HOOKS"] = "true"
	e["TURN_DEADLINE"] = "10s"
	e["REMINDER_DELAY"] = "60s"
	e["HANDOFF_DELAY"] = "120s"
	e["LLM_PROVIDER"] = "anthropic"
	e["LLM_MODEL"] = "claude-haiku-5-5"
	e["ANTHROPIC_API_KEY"] = "test-key"
	e["CONTACT_WINDOW"] = "09:30-20:15"
	e["LOG_LEVEL"] = "debug"

	cfg, err := LoadFrom(e)
	require.NoError(t, err)
	assert.True(t, cfg.EvalHooks)
	assert.Equal(t, 10*time.Second, cfg.TurnDeadline)
	assert.Equal(t, time.Minute, cfg.ReminderDelay)
	assert.True(t, cfg.LLMEnabled())
	assert.Equal(t, 9*time.Hour+30*time.Minute, cfg.ContactWindow.Start)
	assert.Equal(t, 20*time.Hour+15*time.Minute, cfg.ContactWindow.End)
}

func TestLoadValidationErrors(t *testing.T) {
	cases := map[string]struct {
		mutate func(map[string]string)
		want   string
	}{
		"missing db":        {func(e map[string]string) { delete(e, "DATABASE_URL") }, "DATABASE_URL"},
		"short secret":      {func(e map[string]string) { e["APP_SECRET"] = "short" }, "APP_SECRET"},
		"bad llm mode":      {func(e map[string]string) { e["LLM_MODE"] = "sometimes" }, "LLM_MODE"},
		"provider no key":   {func(e map[string]string) { e["LLM_PROVIDER"] = "groq"; e["LLM_MODEL"] = "m" }, "GROQ_API_KEY"},
		"provider no model": {func(e map[string]string) { e["LLM_PROVIDER"] = "gemini"; e["GEMINI_API_KEY"] = "k" }, "LLM_MODEL"},
		"bad provider":      {func(e map[string]string) { e["LLM_PROVIDER"] = "openai" }, "LLM_PROVIDER"},
		"rpm too high":      {func(e map[string]string) { e["TMS_RPM"] = "31" }, "TMS_RPM"},
		"bad window":        {func(e map[string]string) { e["CONTACT_WINDOW"] = "8-21" }, "CONTACT_WINDOW"},
		"bad chaos":         {func(e map[string]string) { e["CHAOS"] = "maybe" }, "CHAOS"},
		"bad log level":     {func(e map[string]string) { e["LOG_LEVEL"] = "loud" }, "LOG_LEVEL"},
		"bad public url":    {func(e map[string]string) { e["PUBLIC_BASE_URL"] = "ftp://x" }, "PUBLIC_BASE_URL"},
		"handoff<=reminder": {func(e map[string]string) { e["HANDOFF_DELAY"] = "1h" }, "HANDOFF_DELAY"},
		"bad duration":      {func(e map[string]string) { e["TURN_DEADLINE"] = "25" }, "TURN_DEADLINE"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			e := baseEnv()
			tc.mutate(e)
			_, err := LoadFrom(e)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
		})
	}
}

func TestSecretsNotInErrors(t *testing.T) {
	e := baseEnv()
	e["APP_SECRET"] = "supersecret"
	_, err := LoadFrom(e)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "supersecret")
}

func TestContactWindowContains(t *testing.T) {
	var w ContactWindow
	require.NoError(t, w.UnmarshalText([]byte("08:00-21:00")))
	at := func(h, m int) time.Time { return time.Date(2026, 12, 22, h, m, 0, 0, time.UTC) }
	assert.False(t, w.Contains(at(7, 59)))
	assert.True(t, w.Contains(at(8, 0)))
	assert.True(t, w.Contains(at(20, 59)))
	assert.False(t, w.Contains(at(21, 0)))

	var night ContactWindow
	require.NoError(t, night.UnmarshalText([]byte("22:00-06:00")))
	assert.True(t, night.Contains(at(23, 0)))
	assert.True(t, night.Contains(at(5, 59)))
	assert.False(t, night.Contains(at(12, 0)))
}

func TestParseOpsUsers(t *testing.T) {
	us, err := ParseOpsUsers(" Ritu:lead:p:a:ss , fatima:ops:x ,")
	require.NoError(t, err)
	require.Len(t, us, 2)
	assert.Equal(t, OpsUser{Username: "ritu", Role: "lead", Password: "p:a:ss"}, us[0])
	assert.Equal(t, "ops", us[1].Role)

	for _, bad := range []string{"ritu:admin:x", "ritu:lead", "ritu:lead:", ":ops:x", "a:ops:x,A:lead:y"} {
		_, err := ParseOpsUsers(bad)
		assert.Error(t, err, bad)
		if err != nil {
			assert.NotContains(t, err.Error(), "x:", "error must not echo passwords")
		}
	}
	e := baseEnv()
	e["OPS_USERS"] = "ritu:boss:secretpw"
	_, err = LoadFrom(e)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "secretpw")

	cfg, err := LoadFrom(baseEnv())
	require.NoError(t, err)
	assert.InDelta(t, 0.136, cfg.MsgCostINR, 1e-9)
	assert.InDelta(t, 175, cfg.RTOCostINR, 1e-9)
	assert.InDelta(t, 92.9, cfg.USDToINR, 1e-9)

	e = baseEnv()
	e["USD_INR"] = "0"
	_, err = LoadFrom(e)
	assert.ErrorContains(t, err, "USD_INR")
}

func TestPublicBaseURLOnRender(t *testing.T) {
	environ := baseEnv()
	environ["RENDER_EXTERNAL_URL"] = "https://ndr-rescue.onrender.com"
	cfg, err := LoadFrom(environ)
	require.NoError(t, err)
	assert.Equal(t, "https://ndr-rescue.onrender.com", cfg.PublicBaseURL)

	environ["PUBLIC_BASE_URL"] = "https://ndr.example.org"
	cfg, err = LoadFrom(environ)
	require.NoError(t, err)
	assert.Equal(t, "https://ndr.example.org", cfg.PublicBaseURL, "an explicit address wins")
}
