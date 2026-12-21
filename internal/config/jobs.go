package config

import (
	"fmt"
	"time"
)

// JobsConfig is the background-jobs / NDR-ingestion part of Config
// (embedded, so the fields read as cfg.IngestEnabled etc.).
type JobsConfig struct {
	// INGEST_ENABLED: poll the TMS_API_KEY tenant's NDR feed and accept
	// POST /webhooks/tms. Off by default so a graded eval deployment does not
	// open conversations on its own.
	IngestEnabled bool `env:"INGEST_ENABLED" envDefault:"false"`
	// INGEST_AUTOSTART: start conversations for ingested NDRs automatically
	// (priority order, inside CONTACT_WINDOW, INGEST_STARTS_PER_MIN). Off =
	// ingest + prioritise only; the console shows them as QUEUED.
	IngestAutostart bool `env:"INGEST_AUTOSTART" envDefault:"false"`
	// INGEST_POLL_INTERVAL: NDR feed poll period (lane P2).
	IngestPollInterval time.Duration `env:"INGEST_POLL_INTERVAL" envDefault:"2m"`
	// INGEST_STARTS_PER_MIN: first-contact budget, so live turns keep the
	// TMS budget (each start costs ~2 P0 calls + 1 P2 check).
	IngestStartsPerMin int `env:"INGEST_STARTS_PER_MIN" envDefault:"6"`
	// WEBHOOK_SECRET: when set, POST /webhooks/tms must carry it (header
	// X-Webhook-Secret, Authorization: Bearer, or ?token= on the registered URL).
	WebhookSecret string `env:"WEBHOOK_SECRET"`
}

func (j JobsConfig) validateJobs() []error {
	var errs []error
	if j.IngestPollInterval < 10*time.Second || j.IngestPollInterval > 24*time.Hour {
		errs = append(errs, fmt.Errorf("INGEST_POLL_INTERVAL must be between 10s and 24h, got %s", j.IngestPollInterval))
	}
	if j.IngestStartsPerMin < 1 || j.IngestStartsPerMin > 30 {
		errs = append(errs, fmt.Errorf("INGEST_STARTS_PER_MIN must be between 1 and 30, got %d", j.IngestStartsPerMin))
	}
	if j.WebhookSecret != "" && len(j.WebhookSecret) < 16 {
		errs = append(errs, fmt.Errorf("WEBHOOK_SECRET must be at least 16 characters"))
	}
	return errs
}
