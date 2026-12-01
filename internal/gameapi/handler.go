package gameapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"

	"matchcore/internal/roomstate"
)

var (
	errBadRequest   = errors.New("bad_request")
	errUnauthorized = errors.New("unauthorized")
	errNotFound     = errors.New("not_found")
	errMethod       = errors.New("method_not_allowed")
	errTooLarge     = errors.New("body_too_large")
	errMedia        = errors.New("unsupported_media_type")
)

type handler struct {
	state   *roomstate.Store
	rooms   []roomstate.Definition
	redis   *redis.Client
	prefix  string
	secret  []byte
	ttl     time.Duration
	pageMax int
}

func New(state *roomstate.Store, client *redis.Client, prefix, secret string, tokenTTL time.Duration, pageMax int) http.Handler {
	h := &handler{state: state, redis: client, prefix: prefix, secret: []byte(secret), ttl: tokenTTL, pageMax: pageMax}
	if state != nil {
		h.rooms = state.Definitions()
	}
	return h
}

func decode(raw []byte, into any) error {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '{' {
		return errBadRequest
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(into); err != nil {
		return errBadRequest
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return errBadRequest
	}
	return nil
}

func httpError(err error) (int, string) {
	switch {
	case err == nil:
		return http.StatusOK, ""
	case errors.Is(err, errBadRequest), errors.Is(err, roomstate.ErrInvalid):
		return http.StatusBadRequest, "bad_request"
	case errors.Is(err, errUnauthorized):
		return http.StatusUnauthorized, "unauthorized"
	case errors.Is(err, roomstate.ErrSessionNotFound):
		return http.StatusNotFound, "session_not_found"
	case errors.Is(err, errNotFound), errors.Is(err, roomstate.ErrRoomNotFound):
		return http.StatusNotFound, "not_found"
	case errors.Is(err, errMethod):
		return http.StatusMethodNotAllowed, "method_not_allowed"
	case errors.Is(err, errMedia):
		return http.StatusUnsupportedMediaType, "unsupported_media_type"
	case errors.Is(err, errTooLarge):
		return http.StatusRequestEntityTooLarge, "body_too_large"
	case errors.Is(err, roomstate.ErrNoRoom):
		return http.StatusConflict, "no_room"
	case errors.Is(err, roomstate.ErrAlreadyJoined):
		return http.StatusConflict, "already_joined"
	case errors.Is(err, roomstate.ErrConflict):
		return http.StatusConflict, "request_conflict"
	default:
		return http.StatusServiceUnavailable, "data_unavailable"
	}
}

func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	data, err := h.handle(w, r)
	status, message := httpError(err)
	code := status
	if status == http.StatusOK {
		code = 0
	} else {
		data = nil
	}
	if status == http.StatusMethodNotAllowed {
		w.Header().Set("Allow", "POST")
	}
	if status == http.StatusUnauthorized && r.URL.Path != "/v1/game/authorization" {
		w.Header().Set("WWW-Authenticate", "Bearer")
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(struct {
		Code  int    `json:"code"`
		Msg   string `json:"msg"`
		Data  any    `json:"data"`
		LogID string `json:"logid"`
		T     int64  `json:"t"`
	}{code, message, data, randomHex(12), time.Now().UnixMilli()})
}

func (h *handler) handle(w http.ResponseWriter, r *http.Request) (any, error) {
	if r.Method != http.MethodPost {
		return nil, errMethod
	}
	action, found := strings.CutPrefix(r.URL.Path, "/v1/game/")
	if !found {
		return nil, errNotFound
	}
	if h.state == nil || h.redis == nil || len(h.secret) == 0 || h.ttl.Milliseconds() < 1 || h.pageMax < 1 {
		return nil, errors.New("game api unavailable")
	}
	if action != "authorization" {
		if err := h.authenticate(r); err != nil {
			return nil, err
		}
	}
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/json" {
		return nil, errMedia
	}
	body := http.MaxBytesReader(w, r.Body, 64*1024)
	defer body.Close()
	raw, err := io.ReadAll(body)
	if err != nil {
		var limit *http.MaxBytesError
		if errors.As(err, &limit) {
			return nil, errTooLarge
		}
		return nil, errBadRequest
	}
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return nil, errBadRequest
	}
	switch action {
	case "info", "available", "best":
		return h.list(r, raw, action, query)
	case "join":
		return h.join(r, raw, query)
	}
	// Endpoints accepting query options handle them above.
	if len(query) > 0 {
		return nil, errBadRequest
	}
	switch action {
	case "authorization":
		return h.authorize(r, raw)
	case "player", "pending", "confirm", "leave", "online", "offline":
		return h.session(r, raw, action)
	case "status":
		return h.status(r, raw)
	case "stats":
		var empty struct{}
		if err := decode(raw, &empty); err != nil {
			return nil, err
		}
		stats, err := h.state.Stats(r.Context())
		if err != nil {
			return nil, err
		}
		return stats, nil
	default:
		return nil, errNotFound
	}
}
