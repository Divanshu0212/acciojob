package store

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/Divanshu0212/acciojob/internal/tms"
)

// NDREvent is one ndr_events row. CustomerName and Phone are PII: never
// log them.
type NDREvent struct {
	ID                string
	TenantID          string
	NDRID             string
	AWB               string
	Brand             string
	ReasonCode        string
	CourierRemark     string
	AttemptNo         int
	AttemptedAt       *time.Time
	PaymentMode       string
	CODAmount         int64
	CustomerName      string
	Phone             string
	PreferredLanguage string // "" = unknown
	City              string
	Pincode           string
	Address           tms.Address
	Items             []tms.Item
	TMSStatus         string
	Source            string
	ReceivedAt        time.Time
	UpdatedAt         time.Time
}

// ItemNames joins item names ("Kurta, Trimmer").
func (n NDREvent) ItemNames() string {
	out := ""
	for i, it := range n.Items {
		if i > 0 {
			out += ", "
		}
		out += it.Name
	}
	return out
}

const ndrCols = `id, tenant_id, ndr_id, awb, brand, reason_code, coalesce(courier_remark, ''), attempt_no,
	attempted_at, coalesce(payment_mode, ''), cod_amount, coalesce(customer_name, ''), coalesce(phone, ''),
	coalesce(preferred_language, ''), coalesce(city, ''), coalesce(pincode, ''), address_json, items_json,
	coalesce(tms_status, ''), source, received_at, updated_at`

func scanNDR(row interface{ Scan(...any) error }) (NDREvent, error) {
	var n NDREvent
	var addr, items []byte
	err := row.Scan(&n.ID, &n.TenantID, &n.NDRID, &n.AWB, &n.Brand, &n.ReasonCode, &n.CourierRemark, &n.AttemptNo,
		&n.AttemptedAt, &n.PaymentMode, &n.CODAmount, &n.CustomerName, &n.Phone, &n.PreferredLanguage, &n.City,
		&n.Pincode, &addr, &items, &n.TMSStatus, &n.Source, &n.ReceivedAt, &n.UpdatedAt)
	if err != nil {
		return NDREvent{}, NotFound(err)
	}
	_ = json.Unmarshal(addr, &n.Address)
	_ = json.Unmarshal(items, &n.Items)
	return n, nil
}

// UpsertNDR inserts or refreshes an NDR keyed by (tenant, ndr_id) and
// returns the stored row. Idempotent: the same NDR twice is one row.
func UpsertNDR(ctx context.Context, q DBTX, tenantID string, n tms.NDR, source string, now time.Time) (NDREvent, error) {
	addr, _ := json.Marshal(n.Address)
	items, _ := json.Marshal(n.Items)
	if n.Items == nil {
		items = []byte("[]")
	}
	raw, _ := json.Marshal(n)
	var lang any
	if n.Customer.PreferredLanguage != nil && *n.Customer.PreferredLanguage != "" {
		lang = *n.Customer.PreferredLanguage
	}
	var at any
	if !n.AttemptedAt.IsZero() {
		at = n.AttemptedAt
	}
	attempt := n.AttemptNo
	if attempt <= 0 {
		attempt = 1
	}
	var status any
	if n.Status != "" {
		status = n.Status
	}
	ev, err := scanNDR(q.QueryRow(ctx, `
		INSERT INTO ndr_events (tenant_id, ndr_id, awb, brand, reason_code, courier_remark, attempt_no, attempted_at,
		                        payment_mode, cod_amount, customer_name, phone, preferred_language, city, pincode,
		                        address_json, items_json, tms_status, source, raw_json, received_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $21)
		ON CONFLICT (tenant_id, ndr_id) DO UPDATE SET
			awb = excluded.awb, brand = excluded.brand, reason_code = excluded.reason_code,
			courier_remark = excluded.courier_remark, attempt_no = excluded.attempt_no,
			attempted_at = excluded.attempted_at, payment_mode = excluded.payment_mode,
			cod_amount = excluded.cod_amount, customer_name = excluded.customer_name, phone = excluded.phone,
			preferred_language = excluded.preferred_language, city = excluded.city, pincode = excluded.pincode,
			address_json = excluded.address_json, items_json = excluded.items_json,
			tms_status = coalesce(excluded.tms_status, ndr_events.tms_status),
			raw_json = excluded.raw_json, updated_at = excluded.updated_at
		RETURNING `+ndrCols,
		tenantID, n.NDRID, n.AWB, n.Brand, n.ReasonCode, n.CourierRemark, attempt, at, n.PaymentMode, int64(n.CODAmount),
		n.Customer.Name, n.Customer.Phone, lang, n.Address.City, n.Address.Pincode, addr, items, status, source, raw, now))
	if err != nil {
		return NDREvent{}, fmt.Errorf("store: upsert ndr: %w", err)
	}
	return ev, nil
}

// GetNDREvent loads an ndr_events row by id.
func GetNDREvent(ctx context.Context, q DBTX, id string) (NDREvent, error) {
	return scanNDR(q.QueryRow(ctx, `SELECT `+ndrCols+` FROM ndr_events WHERE id = $1`, id))
}
