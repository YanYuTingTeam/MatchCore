package gameapi

import (
	"encoding/json"
	"net/http"

	"matchcore/internal/roomstate"
)

type statusReport struct {
	Proxy  string `json:"proxy"`
	Group  string `json:"group"`
	Game   string `json:"game"`
	Status *int   `json:"status"`
}

func (h *handler) status(r *http.Request, raw []byte) (any, error) {
	var req struct {
		statusReport
		Rooms []statusReport  `json:"rooms"`
		TTL   json.RawMessage `json:"ttlms"`
	}
	if err := decode(raw, &req); err != nil {
		return nil, err
	}
	var ttl int64
	if req.TTL != nil && (json.Unmarshal(req.TTL, &ttl) != nil || ttl < 1 || ttl > roomstate.MaxStatusTTLMillis) {
		return nil, errBadRequest
	}
	reports := req.Rooms
	if req.Rooms == nil {
		reports = []statusReport{req.statusReport}
	} else if req.statusReport != (statusReport{}) {
		return nil, errBadRequest
	}
	if len(reports) < 1 || len(reports) > roomstate.MaxStatusBatch {
		return nil, errBadRequest
	}
	updates := make([]roomstate.StatusUpdate, 0, len(reports))
	for _, row := range reports {
		if row.Proxy == "" || row.Group == "" || row.Game == "" || row.Status == nil {
			return nil, errBadRequest
		}
		room := roomstate.Definition{Proxy: row.Proxy, Group: row.Group, Game: row.Game}
		updates = append(updates, roomstate.StatusUpdate{Room: room, Status: *row.Status})
	}
	if err := h.state.SetStatuses(r.Context(), updates, ttl); err != nil {
		return nil, err
	}
	if req.Rooms == nil {
		return struct {
			Status int `json:"status"`
		}{*req.Status}, nil
	}
	return struct {
		Updated int `json:"updated"`
	}{len(updates)}, nil
}
