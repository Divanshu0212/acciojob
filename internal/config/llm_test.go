package config

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLLMChainKeysAndLimits(t *testing.T) {
	e := baseEnv()
	e["LLM_PROVIDER"] = " Gemini , groq,gemini"
	e["GEMINI_API_KEY"] = "g-single"
	e["GEMINI_API_KEYS"] = "g-one, g-two,,g-single"
	e["GROQ_API_KEYS"] = "q-one"
	e["GEMINI_MODEL"] = "gemini-2.5-flash-lite"
	e["GROQ_MODEL"] = "llama-3.1-8b-instant"
	e["LLM_KEY_RPM"] = "gemini=12"
	e["LLM_KEY_RPD"] = "500,groq=14400"
	e["LLM_COOLDOWN"] = "90s"

	cfg, err := LoadFrom(e)
	require.NoError(t, err)
	assert.Equal(t, []string{"gemini", "groq"}, cfg.LLMChain())
	assert.Equal(t, []string{"g-single", "g-one", "g-two"}, cfg.GeminiKeys())
	assert.Equal(t, []string{"q-one"}, cfg.GroqKeys())
	assert.Equal(t, "gemini-2.5-flash-lite", cfg.ModelFor(LLMProviderGemini))
	assert.Equal(t, "llama-3.1-8b-instant", cfg.ModelFor(LLMProviderGroq))
	assert.Equal(t, 12, cfg.KeyRPM(LLMProviderGemini))
	assert.Equal(t, DefaultGroqKeyRPM, cfg.KeyRPM(LLMProviderGroq))
	assert.Equal(t, 500, cfg.KeyRPD(LLMProviderGemini))
	assert.Equal(t, 14400, cfg.KeyRPD(LLMProviderGroq))
	assert.Equal(t, 90*time.Second, cfg.LLMCooldown)
	assert.True(t, cfg.LLMEnabled())
}

func TestLLMDefaultsAndBackwardCompat(t *testing.T) {
	e := baseEnv()
	e["LLM_PROVIDER"] = "groq"
	e["LLM_MODEL"] = "openai/gpt-oss-20b"
	e["GROQ_API_KEY"] = "q"
	cfg, err := LoadFrom(e)
	require.NoError(t, err)
	assert.Equal(t, []string{"groq"}, cfg.LLMChain())
	assert.Equal(t, "openai/gpt-oss-20b", cfg.ModelFor(LLMProviderGroq))
	assert.Equal(t, DefaultGeminiKeyRPM, cfg.KeyRPM(LLMProviderGemini))
	assert.Equal(t, DefaultGroqKeyRPM, cfg.KeyRPM(LLMProviderGroq))
	assert.Equal(t, 0, cfg.KeyRPD(LLMProviderGroq))
	assert.Equal(t, time.Minute, cfg.LLMCooldown)
	assert.Contains(t, strings.Join(cfg.Warnings(), "\n"), "LLM_KEY_RPM")

	e["LLM_KEY_RPM"] = "20"
	cfg, err = LoadFrom(e)
	require.NoError(t, err)
	assert.Equal(t, 20, cfg.KeyRPM(LLMProviderGemini))
	assert.Equal(t, 20, cfg.KeyRPM(LLMProviderGroq))
}

func TestLLMValidation(t *testing.T) {
	cases := map[string]struct {
		mut  func(map[string]string)
		want string
	}{
		"chain needs every key": {func(e map[string]string) {
			e["LLM_PROVIDER"] = "gemini,groq"
			e["GEMINI_API_KEYS"] = "a,b"
			e["GEMINI_MODEL"], e["GROQ_MODEL"] = "g", "q"
		}, "GROQ_API_KEY"},
		"chain shares LLM_MODEL": {func(e map[string]string) {
			e["LLM_PROVIDER"] = "gemini,groq"
			e["GEMINI_API_KEY"], e["GROQ_API_KEY"] = "a", "b"
			e["LLM_MODEL"] = "m"
		}, "GEMINI_MODEL / GROQ_MODEL"},
		"unknown chain member": {func(e map[string]string) {
			e["LLM_PROVIDER"] = "gemini,openai"
			e["GEMINI_API_KEY"], e["LLM_MODEL"] = "a", "m"
		}, "LLM_PROVIDER"},
		"bad rpm":      {func(e map[string]string) { e["LLM_KEY_RPM"] = "gemini=fast" }, "LLM_KEY_RPM"},
		"bad rpd":      {func(e map[string]string) { e["LLM_KEY_RPD"] = "openai=5" }, "LLM_KEY_RPD"},
		"bad cooldown": {func(e map[string]string) { e["LLM_COOLDOWN"] = "10ms" }, "LLM_COOLDOWN"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			e := baseEnv()
			tc.mut(e)
			_, err := LoadFrom(e)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
			for _, k := range []string{"a,b"} {
				assert.NotContains(t, err.Error(), k)
			}
		})
	}
}

func TestLoadLLMFromNeedsNoServerVars(t *testing.T) {
	cfg, err := LoadLLMFrom(map[string]string{"GROQ_API_KEYS": "q1,q2", "LLM_PROVIDER": "groq", "GROQ_MODEL": "m"})
	require.NoError(t, err)
	assert.Equal(t, []string{"q1", "q2"}, cfg.GroqKeys())
	_, err = LoadLLMFrom(map[string]string{"LLM_PROVIDER": "groq", "GROQ_MODEL": "m"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "GROQ_API_KEY")
}
