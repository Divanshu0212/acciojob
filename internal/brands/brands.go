// Package brands holds per-brand policy (docs/PLANNING.md §5.9): tone,
// languages, allowed actions, autonomy, timers, quiet hours, amendment and
// escalation limits. Defaults are embedded YAML, seeded into brand_configs
// at startup when absent; Get falls back to the "default" profile for
// unknown brands.
package brands

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/go-playground/validator/v10"
	"gopkg.in/yaml.v3"

	"github.com/Divanshu0212/acciojob/internal/clock"
	"github.com/Divanshu0212/acciojob/internal/store"
)

//go:embed defaults.yaml
var defaultsYAML []byte

// DefaultName is the fallback profile's key in brand_configs.
const DefaultName = "default"

// Autonomy levels (§7.4).
const (
	AutonomyAuto          = "auto"
	AutonomyApproveWrites = "approve_writes"
	AutonomyDraftOnly     = "draft_only"
)

// QuietHours is the no-contact window in IST ("21:00".."08:00").
type QuietHours struct {
	Start string `json:"start" yaml:"start" validate:"omitempty,hhmm"`
	End   string `json:"end" yaml:"end" validate:"omitempty,hhmm"`
}

// Config is a BrandConfig (api-contract).
type Config struct {
	Brand              string     `json:"brand" yaml:"brand" validate:"required,max=100"`
	Tone               string     `json:"tone" yaml:"tone" validate:"oneof=warm crisp formal"`
	Languages          []string   `json:"languages" yaml:"languages" validate:"min=1,dive,oneof=en hinglish hi ta tanglish"`
	AllowedActions     []string   `json:"allowed_actions" yaml:"allowed_actions" validate:"dive,oneof=reattempt address_update prepaid rto"`
	Autonomy           string     `json:"autonomy" yaml:"autonomy" validate:"oneof=auto approve_writes draft_only"`
	ReminderDelayS     int        `json:"reminder_delay_s" yaml:"reminder_delay_s" validate:"min=0,max=604800"`
	HandoffDelayS      int        `json:"handoff_delay_s" yaml:"handoff_delay_s" validate:"min=0,max=604800"`
	QuietHours         QuietHours `json:"quiet_hours" yaml:"quiet_hours"`
	MaxAmendments      int        `json:"max_amendments" yaml:"max_amendments" validate:"min=0,max=5"`
	EscalateIfCODAbove *int       `json:"escalate_if_cod_above" yaml:"escalate_if_cod_above" validate:"omitempty,min=0"`
	OpsContact         string     `json:"ops_contact" yaml:"ops_contact" validate:"required,max=200"`
	ForbiddenPhrases   []string   `json:"forbidden_phrases" yaml:"forbidden_phrases" validate:"dive,max=100"`
	AgentEnabled       bool       `json:"agent_enabled" yaml:"agent_enabled"`
}

// Allows reports whether the brand allows action (empty list allows all).
func (c Config) Allows(action string) bool {
	if len(c.AllowedActions) == 0 {
		return true
	}
	for _, a := range c.AllowedActions {
		if a == action {
			return true
		}
	}
	return false
}

// ContactWindow returns the allowed contact window [start, end) as offsets
// from IST midnight, derived from quiet hours (contact = quiet end .. quiet
// start). ok=false when quiet hours are not set.
func (c Config) ContactWindow() (start, end time.Duration, ok bool) {
	if c.QuietHours.Start == "" || c.QuietHours.End == "" {
		return 0, 0, false
	}
	qs, err1 := parseHHMM(c.QuietHours.Start)
	qe, err2 := parseHHMM(c.QuietHours.End)
	if err1 != nil || err2 != nil || qs == qe {
		return 0, 0, false
	}
	return qe, qs, true
}

func parseHHMM(s string) (time.Duration, error) {
	t, err := time.Parse("15:04", strings.TrimSpace(s))
	if err != nil {
		return 0, err
	}
	return time.Duration(t.Hour())*time.Hour + time.Duration(t.Minute())*time.Minute, nil
}

var validate = func() *validator.Validate {
	v := validator.New(validator.WithRequiredStructEnabled())
	_ = v.RegisterValidation("hhmm", func(fl validator.FieldLevel) bool {
		_, err := parseHHMM(fl.Field().String())
		return err == nil
	})
	return v
}()

// Validate checks c.
func (c Config) Validate() error {
	if err := validate.Struct(c); err != nil {
		return fmt.Errorf("brands: invalid config for %q: %w", c.Brand, err)
	}
	return nil
}

// DecodeJSON decodes a config strictly (unknown keys rejected) and validates it.
func DecodeJSON(b []byte) (Config, error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var c Config
	if err := dec.Decode(&c); err != nil {
		return Config{}, fmt.Errorf("brands: decode: %w", err)
	}
	return c, c.Validate()
}

type defaultsFile struct {
	Default yaml.Node            `yaml:"default"`
	Brands  map[string]yaml.Node `yaml:"brands"`
}

// Defaults parses the embedded YAML: the default profile plus one merged
// config per pilot brand. Unknown keys are rejected.
func Defaults() (Config, []Config, error) {
	var f defaultsFile
	if err := yaml.Unmarshal(defaultsYAML, &f); err != nil {
		return Config{}, nil, fmt.Errorf("brands: parse defaults: %w", err)
	}
	var def Config
	if err := decodeNodeStrict(&f.Default, &def); err != nil {
		return Config{}, nil, fmt.Errorf("brands: default: %w", err)
	}
	def.Brand = DefaultName
	if err := def.Validate(); err != nil {
		return Config{}, nil, err
	}
	names := make([]string, 0, len(f.Brands))
	for n := range f.Brands {
		names = append(names, n)
	}
	sort.Strings(names)
	out := make([]Config, 0, len(names))
	for _, n := range names {
		c := clone(def)
		node := f.Brands[n]
		if err := decodeNodeStrict(&node, &c); err != nil {
			return Config{}, nil, fmt.Errorf("brands: %s: %w", n, err)
		}
		c.Brand = n
		if err := c.Validate(); err != nil {
			return Config{}, nil, err
		}
		out = append(out, c)
	}
	return def, out, nil
}

func decodeNodeStrict(n *yaml.Node, dst *Config) error {
	b, err := yaml.Marshal(n)
	if err != nil {
		return err
	}
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	if err := dec.Decode(dst); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	return nil
}

func clone(c Config) Config {
	c.Languages = append([]string(nil), c.Languages...)
	c.AllowedActions = append([]string(nil), c.AllowedActions...)
	c.ForbiddenPhrases = append([]string(nil), c.ForbiddenPhrases...)
	if c.EscalateIfCODAbove != nil {
		v := *c.EscalateIfCODAbove
		c.EscalateIfCODAbove = &v
	}
	return c
}

// Service reads and writes brand configs.
type Service struct {
	st    *store.Store
	clock clock.Clock
	def   Config
}

// NewService builds a Service (embedded defaults must parse).
func NewService(st *store.Store, clk clock.Clock) (*Service, error) {
	def, _, err := Defaults()
	if err != nil {
		return nil, err
	}
	if clk == nil {
		clk = clock.Real{}
	}
	return &Service{st: st, clock: clk, def: def}, nil
}

// Seed inserts the default profile and the pilot brands when absent.
// Returns how many rows were inserted.
func (s *Service) Seed(ctx context.Context) (int, error) {
	def, all, err := Defaults()
	if err != nil {
		return 0, err
	}
	n := 0
	for _, c := range append([]Config{def}, all...) {
		b, _ := json.Marshal(c)
		ok, err := store.InsertBrandIfAbsent(ctx, s.st.Pool, c.Brand, b, s.clock.Now())
		if err != nil {
			return n, err
		}
		if ok {
			n++
		}
	}
	return n, nil
}

// Get returns brand's config, falling back to the stored default profile,
// then to the embedded default. The returned Brand is always the asked name.
func (s *Service) Get(ctx context.Context, brand string) (Config, error) {
	for _, name := range []string{brand, DefaultName} {
		if name == "" {
			continue
		}
		row, err := store.GetBrand(ctx, s.st.Pool, name)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return Config{}, err
		}
		c := clone(s.def)
		if err := json.Unmarshal(row.ConfigJSON, &c); err != nil {
			return Config{}, fmt.Errorf("brands: decode %s: %w", name, err)
		}
		c.Brand = brand
		return c, nil
	}
	c := clone(s.def)
	c.Brand = brand
	return c, nil
}

// List returns every stored config (default profile included).
func (s *Service) List(ctx context.Context) ([]Config, error) {
	rows, err := store.ListBrands(ctx, s.st.Pool)
	if err != nil {
		return nil, err
	}
	out := make([]Config, 0, len(rows))
	for _, r := range rows {
		c := clone(s.def)
		if err := json.Unmarshal(r.ConfigJSON, &c); err != nil {
			return nil, fmt.Errorf("brands: decode %s: %w", r.Brand, err)
		}
		c.Brand = r.Brand
		out = append(out, c)
	}
	return out, nil
}

// Put validates and stores a config.
func (s *Service) Put(ctx context.Context, c Config, by string) (Config, error) {
	if err := c.Validate(); err != nil {
		return Config{}, err
	}
	b, _ := json.Marshal(c)
	if _, err := store.UpsertBrand(ctx, s.st.Pool, c.Brand, b, by, s.clock.Now()); err != nil {
		return Config{}, err
	}
	return c, nil
}
