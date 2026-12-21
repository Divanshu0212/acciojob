package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// SettingsKey is the app_settings row holding Settings.
const SettingsKey = "settings"

// ChaosSettings mirrors the contract's Chaos (applied by the chaos proxy).
type ChaosSettings struct {
	Enabled       bool    `json:"enabled"`
	P500          float64 `json:"p500"`
	PLostResponse float64 `json:"p_lost_response"`
	P429          float64 `json:"p429"`
	LatencyMS     int     `json:"latency_ms"`
}

// Settings are the runtime switches that survive restarts (kill switch,
// chaos, timer overrides). Zero value = agent on, no overrides.
type Settings struct {
	// AgentEnabled is the global kill switch (false = every brand off).
	AgentEnabled bool          `json:"agent_enabled"`
	KilledBrands []string      `json:"killed_brands"`
	Chaos        ChaosSettings `json:"chaos"`
	// ReminderDelayS / HandoffDelayS override every brand and the env
	// defaults when > 0 (demo time controls).
	ReminderDelayS int `json:"reminder_delay_s,omitempty"`
	HandoffDelayS  int `json:"handoff_delay_s,omitempty"`
}

// DefaultSettings is what an empty table means.
func DefaultSettings() Settings { return Settings{AgentEnabled: true, KilledBrands: []string{}} }

// BrandKilled reports whether the agent is off for brand (globally or per brand).
func (s Settings) BrandKilled(brand string) bool {
	if !s.AgentEnabled {
		return true
	}
	return slices.ContainsFunc(s.KilledBrands, func(b string) bool { return strings.EqualFold(b, brand) })
}

// GetSettings loads Settings (defaults when absent).
func GetSettings(ctx context.Context, q DBTX) (Settings, error) {
	var raw []byte
	err := q.QueryRow(ctx, `SELECT value_json FROM app_settings WHERE key = $1`, SettingsKey).Scan(&raw)
	if err != nil {
		if errors.Is(NotFound(err), ErrNotFound) {
			return DefaultSettings(), nil
		}
		return Settings{}, fmt.Errorf("store: get settings: %w", err)
	}
	s := DefaultSettings()
	if err := json.Unmarshal(raw, &s); err != nil {
		return Settings{}, fmt.Errorf("store: decode settings: %w", err)
	}
	if s.KilledBrands == nil {
		s.KilledBrands = []string{}
	}
	return s, nil
}

// SetSettings stores Settings.
func SetSettings(ctx context.Context, q DBTX, s Settings, by string, now time.Time) error {
	if by == "" {
		by = "system"
	}
	if s.KilledBrands == nil {
		s.KilledBrands = []string{}
	}
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	_, err = q.Exec(ctx, `INSERT INTO app_settings (key, value_json, updated_by, updated_at) VALUES ($1, $2, $3, $4)
		ON CONFLICT (key) DO UPDATE SET value_json = excluded.value_json, updated_by = excluded.updated_by,
			updated_at = excluded.updated_at`, SettingsKey, b, by, now)
	if err != nil {
		return fmt.Errorf("store: set settings: %w", err)
	}
	return nil
}
