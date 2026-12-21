package store

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

// BrandRow is one brand_configs row; ConfigJSON is decoded by internal/brands.
type BrandRow struct {
	Brand      string
	Version    int
	ConfigJSON json.RawMessage
	UpdatedBy  string
	UpdatedAt  time.Time
}

func scanBrand(row interface{ Scan(...any) error }) (BrandRow, error) {
	var b BrandRow
	if err := row.Scan(&b.Brand, &b.Version, &b.ConfigJSON, &b.UpdatedBy, &b.UpdatedAt); err != nil {
		return BrandRow{}, NotFound(err)
	}
	return b, nil
}

// InsertBrandIfAbsent seeds a brand config; existing rows are left alone.
func InsertBrandIfAbsent(ctx context.Context, q DBTX, brand string, cfg json.RawMessage, now time.Time) (bool, error) {
	tag, err := q.Exec(ctx, `INSERT INTO brand_configs (brand, version, config_json, updated_by, updated_at)
		VALUES ($1, 1, $2, 'system', $3) ON CONFLICT (brand) DO NOTHING`, brand, []byte(cfg), now)
	if err != nil {
		return false, fmt.Errorf("store: seed brand: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

// GetBrand loads a brand config row.
func GetBrand(ctx context.Context, q DBTX, brand string) (BrandRow, error) {
	return scanBrand(q.QueryRow(ctx, `SELECT brand, version, config_json, updated_by, updated_at FROM brand_configs WHERE brand = $1`, brand))
}

// ListBrands returns every brand config, by name.
func ListBrands(ctx context.Context, q DBTX) ([]BrandRow, error) {
	rows, err := q.Query(ctx, `SELECT brand, version, config_json, updated_by, updated_at FROM brand_configs ORDER BY brand`)
	if err != nil {
		return nil, fmt.Errorf("store: list brands: %w", err)
	}
	defer rows.Close()
	var out []BrandRow
	for rows.Next() {
		b, err := scanBrand(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// UpsertBrand writes a brand config and bumps its version.
func UpsertBrand(ctx context.Context, q DBTX, brand string, cfg json.RawMessage, by string, now time.Time) (BrandRow, error) {
	if by == "" {
		by = "system"
	}
	b, err := scanBrand(q.QueryRow(ctx, `
		INSERT INTO brand_configs (brand, version, config_json, updated_by, updated_at) VALUES ($1, 1, $2, $3, $4)
		ON CONFLICT (brand) DO UPDATE SET version = brand_configs.version + 1, config_json = excluded.config_json,
			updated_by = excluded.updated_by, updated_at = excluded.updated_at
		RETURNING brand, version, config_json, updated_by, updated_at`, brand, []byte(cfg), by, now))
	if err != nil {
		return BrandRow{}, fmt.Errorf("store: upsert brand: %w", err)
	}
	return b, nil
}
