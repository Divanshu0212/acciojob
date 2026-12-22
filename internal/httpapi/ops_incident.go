package httpapi

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/Divanshu0212/acciojob/internal/agent/engine"
	"github.com/Divanshu0212/acciojob/internal/incident"
	"github.com/Divanshu0212/acciojob/internal/store"
)

// incident serves the "What happened?" report (internal/incident). Without
// parameters it answers from our own records and, at most, a TMS copy we
// already hold, so it is quick however busy the TMS is; ?tms=read reads the
// shipment first and may change the cause ("the TMS shows something else").
// Both are audited, as different actions, so one opening counts once.
func (m *OpsModule) incident(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	s, err := store.GetConversationSummary(ctx, m.Store.Pool, chi.URLParam(r, "id"))
	if err != nil {
		m.storeError(w, err)
		return
	}
	cfg, err := m.Brands.Get(ctx, s.Brand)
	if err != nil {
		m.internal(w, err)
		return
	}
	read := r.URL.Query().Get("tms") == "read"
	opt := incident.Options{CanRebook: cfg.Allows(engine.ActionReattempt)}
	if c, fresh := m.shipment(ctx, s, read); fresh {
		opt.TMS = incident.ShownAs(c.shipment, c.at)
	} else {
		opt.TMSNoAnswer = read
	}
	opt.Now = m.Clock.Now()
	rep, err := incident.Build(ctx, m.Store.Pool, s.ID, opt)
	if err != nil {
		m.storeError(w, err)
		return
	}
	action := "incident.open"
	if read {
		action = "incident.tms_check"
	}
	m.audit(r, user(r), action, s.ID, map[string]any{"cause": rep.Cause.Code, "trigger": rep.Cause.Trigger, "verdict": rep.Verdict})
	WriteJSON(w, http.StatusOK, rep)
}
