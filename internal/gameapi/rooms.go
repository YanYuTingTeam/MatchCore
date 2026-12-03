package gameapi

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"matchcore/internal/roomstate"
)

type filter struct {
	Proxy  []string `json:"proxy"`
	Group  []string `json:"group"`
	Game   []string `json:"game"`
	Server []string `json:"server"`
}

type names map[string]bool

func nameSet(values []string) names {
	set := make(names, len(values))
	for _, value := range values {
		set[value] = true
	}
	return set
}

func (n names) matches(name string) bool { return len(n) == 0 || n[name] }

func (n names) matchesGroup(group string) bool {
	for {
		if n.matches(group) {
			return true
		}
		i := strings.LastIndexByte(group, '/')
		if i < 0 {
			return false
		}
		group = group[:i]
	}
}

type options struct {
	players    bool
	size, page int
	status     *int
}

func parseOptions(values url.Values, max int) (options, error) {
	o := options{players: true, size: min(10, max), page: 1}
	for key, vs := range values {
		if len(vs) != 1 {
			return o, errBadRequest
		}
		value := vs[0]
		switch key {
		case "player":
			if value != "true" && value != "false" {
				return o, errBadRequest
			}
			o.players = value == "true"
		case "t", "p", "status":
			if key == "status" && value == "null" {
				continue
			}
			n, err := strconv.Atoi(value)
			if err != nil {
				return o, errBadRequest
			}
			switch key {
			case "t":
				if n < 1 || n > max {
					return o, errBadRequest
				}
				o.size = n
			case "p":
				if n < 1 {
					return o, errBadRequest
				}
				o.page = n
			case "status":
				if n < 0 || n > 3 {
					return o, errBadRequest
				}
				o.status = &n
			}
		default:
			return o, errBadRequest
		}
	}
	return o, nil
}

func (h *handler) list(r *http.Request, raw []byte, action string, query url.Values) (any, error) {
	var f filter
	if err := decode(raw, &f); err != nil {
		return nil, err
	}
	o, err := parseOptions(query, h.pageMax)
	if err != nil {
		return nil, err
	}
	return h.state.List(r.Context(), h.candidates(f), roomstate.ListOptions{
		WithPlayers: o.players, AvailableOnly: action != "info", Best: action == "best",
		Status: o.status, Page: o.page, Size: o.size,
	})
}

func (h *handler) candidates(f filter) []roomstate.Definition {
	if len(f.Proxy) == 0 && len(f.Group) == 0 && len(f.Game) == 0 && len(f.Server) == 0 {
		return h.rooms
	}
	proxies, groups, games, servers := nameSet(f.Proxy), nameSet(f.Group), nameSet(f.Game), nameSet(f.Server)
	var selected []roomstate.Definition
	for _, d := range h.rooms {
		if proxies.matches(d.Proxy) && groups.matchesGroup(d.Group) && games.matches(d.Game) && servers.matches(d.Server) {
			selected = append(selected, d)
		}
	}
	return selected
}

func validPlayer(p *roomstate.Player, session bool) bool {
	if p.UUID == "" || p.Name == "" {
		return false
	}
	p.UUID = strings.ToLower(p.UUID)
	return (!session && p.SessionID == "") || (session && lowerHex(p.SessionID, 32))
}

func (h *handler) join(r *http.Request, raw []byte, query url.Values) (any, error) {
	if len(query) > 1 || (len(query) == 1 && !query.Has("player")) {
		return nil, errBadRequest
	}
	if _, err := parseOptions(query, h.pageMax); err != nil {
		return nil, err
	}
	var req struct {
		filter
		Player    roomstate.Player `json:"player"`
		RequestID string           `json:"requestid"`
	}
	if decode(raw, &req) != nil || !validPlayer(&req.Player, false) || req.RequestID == "" {
		return nil, errBadRequest
	}
	candidates := h.candidates(req.filter)
	if len(candidates) == 0 {
		return nil, roomstate.ErrNoRoom
	}
	session, err := h.state.Join(r.Context(), candidates, req.Player, req.RequestID)
	if err != nil {
		return nil, err
	}
	return session, nil
}

func (h *handler) session(r *http.Request, raw []byte, action string) (any, error) {
	var req struct {
		Player roomstate.Player `json:"player"`
		Server string           `json:"server,omitempty"`
	}
	target := action != "player" && action != "pending"
	if decode(raw, &req) != nil || !validPlayer(&req.Player, target) || (req.Server != "") != (action == "pending") {
		return nil, errBadRequest
	}
	ctx := r.Context()
	switch action {
	case "confirm":
		s, err := h.state.Confirm(ctx, req.Player)
		if err != nil {
			return nil, err
		}
		return s, nil
	case "offline", "leave":
		removed, err := h.state.Leave(ctx, req.Player)
		if err != nil {
			return nil, err
		}
		return struct {
			Removed bool `json:"removed"`
		}{removed}, nil
	}
	var items []roomstate.Session
	var err error
	if action == "pending" {
		items, err = h.state.PendingSessions(ctx, req.Player.UUID, req.Player.Name, req.Server)
	} else {
		items, err = h.state.Sessions(ctx, req.Player.UUID, req.Player.Name)
	}
	if err != nil {
		return nil, err
	}
	if action == "online" {
		for _, s := range items {
			if s.Player.SessionID == req.Player.SessionID {
				return s, nil
			}
		}
		return nil, roomstate.ErrSessionNotFound
	}
	if items == nil {
		items = []roomstate.Session{}
	}
	return struct {
		Sessions []roomstate.Session `json:"sessions"`
	}{items}, nil
}
