// Package roomstate manages seat reservations and confirmed room membership.
package roomstate

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/redis/go-redis/v9"
)

const (
	Waiting = iota
	Running
	Closed
	Offline
)

const ReservationTTL = 30 * time.Second
const ReplayWindow = 24 * time.Hour

var (
	ErrInvalid         = errors.New("invalid room operation")
	ErrAlreadyJoined   = errors.New("already in selected room")
	ErrNoRoom          = errors.New("no room available")
	ErrRoomNotFound    = errors.New("room not configured")
	ErrSessionNotFound = errors.New("room session expired or missing")
	ErrConflict        = errors.New("request ID was used for a different selection")
	ErrConfigMismatch  = errors.New("active room uses a different admission configuration")
)

type Definition struct {
	Proxy            string `json:"proxy"`
	Group            string `json:"group"`
	Game             string `json:"game"`
	Server           string `json:"server"`
	Name             string `json:"name"`
	Describe         string `json:"describe"`
	MinPlayer        int    `json:"minplayer"`
	MaxPlayer        int    `json:"maxplayer"`
	AllowAfterJoin   bool   `json:"allowAfterJoin"`
	RequireHeartbeat bool   `json:"requireHeartbeat,omitempty"`
}

type Player struct {
	UUID      string `json:"uuid"`
	Name      string `json:"name"`
	SessionID string `json:"sessionid"`
}

type Room struct {
	Definition
	Status   int      `json:"status"`
	Online   int      `json:"online"`
	Reserved int      `json:"reserved"`
	Players  []Player `json:"players"`
}

func (r Room) Available() bool {
	return (r.Status == Waiting || (r.Status == Running && r.AllowAfterJoin)) && r.Online+r.Reserved < r.MaxPlayer
}

type Session struct {
	Player Player     `json:"player"`
	Room   Definition `json:"room"`
}

type Stats struct {
	Games     int `json:"games"`
	Available int `json:"available"`
	Players   int `json:"players"`  // distinct confirmed UUID/name pairs
	Sessions  int `json:"sessions"` // confirmed room memberships
	Reserved  int `json:"reserved"`
}

type roomRef struct{ proxy, group, game string }

func (d Definition) ref() roomRef { return roomRef{d.Proxy, d.Group, d.Game} }

func digest(parts ...string) string {
	hash := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(hash[:])
}

type entry struct {
	def    Definition
	id     string
	raw    string
	policy string
}

type Store struct {
	client *redis.Client
	prefix string
	rooms  []entry
	byRef  map[roomRef]entry
}

func New(client *redis.Client, prefix string, defs []Definition) (*Store, error) {
	if client == nil || prefix == "" {
		return nil, ErrInvalid
	}
	store := &Store{client: client, prefix: prefix + "roomstate:", byRef: make(map[roomRef]entry, len(defs))}
	for _, d := range defs {
		if d.Game == "" || d.Server == "" || d.MinPlayer < 0 || d.MaxPlayer < 1 || d.MinPlayer > d.MaxPlayer ||
			strings.ContainsRune(d.Proxy+d.Group+d.Game, '\x00') {
			return nil, fmt.Errorf("%w: room %q", ErrInvalid, d.Game)
		}
		if _, exists := store.byRef[d.ref()]; exists {
			return nil, fmt.Errorf("%w: duplicate room %v", ErrInvalid, d.ref())
		}
		raw, err := json.Marshal(d)
		if err != nil {
			return nil, err
		}
		e := entry{d, digest(d.Proxy, d.Group, d.Game), string(raw), digest(d.Server, fmt.Sprint(d.MaxPlayer), fmt.Sprint(d.AllowAfterJoin))}
		store.byRef[d.ref()] = e
		store.rooms = append(store.rooms, e)
	}
	slices.SortFunc(store.rooms, func(a, b entry) int {
		if n := strings.Compare(a.def.Proxy, b.def.Proxy); n != 0 {
			return n
		}
		if n := strings.Compare(a.def.Group, b.def.Group); n != 0 {
			return n
		}
		return strings.Compare(a.def.Game, b.def.Game)
	})
	return store, nil
}

func (s *Store) Definitions() []Definition {
	defs := make([]Definition, len(s.rooms))
	for i, e := range s.rooms {
		defs[i] = e.def
	}
	return defs
}

//go:embed state.lua
var luaSource string
var script = redis.NewScript(luaSource)

func (s *Store) run(ctx context.Context, args ...any) ([]any, error) {
	v, err := script.Run(ctx, s.client, []string{s.prefix}, args...).Slice()
	if err != nil {
		return nil, err
	}
	if len(v) == 0 {
		return nil, errors.New("empty roomstate reply")
	}
	switch v[0] {
	case "ok":
		return v[1:], nil
	case "missing":
		return nil, ErrSessionNotFound
	case "already":
		return nil, ErrAlreadyJoined
	case "full":
		return nil, ErrNoRoom
	case "conflict":
		return nil, ErrConflict
	case "mismatch":
		return nil, ErrConfigMismatch
	default:
		return nil, fmt.Errorf("unexpected roomstate reply %v", v[0])
	}
}

var uuidPattern = regexp.MustCompile(`^[[:xdigit:]]{8}-[[:xdigit:]]{4}-[[:xdigit:]]{4}-[[:xdigit:]]{4}-[[:xdigit:]]{12}$`)
var sessionPattern = regexp.MustCompile(`^[a-f0-9]{32}$`)

func identity(uuid, name string) (string, error) {
	if !uuidPattern.MatchString(uuid) || name == "" || strings.TrimSpace(name) != name || len(name) > 64 ||
		!utf8.ValidString(name) || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return "", ErrInvalid
	}
	return digest(strings.ToLower(uuid), name), nil
}

func parseSession(raw any) (Session, error) {
	var session Session
	body, ok := raw.(string)
	if !ok {
		return session, errors.New("invalid stored session")
	}
	err := json.Unmarshal([]byte(body), &session)
	return session, err
}

// Join reserves exactly one seat. Use the same requestID when retrying an
// uncertain result. An expired or released reservation is a terminal result
// for that requestID during ReplayWindow.
func (s *Store) Join(ctx context.Context, candidates []Definition, player Player, requestID string) (Session, error) {
	var empty Session
	id, err := identity(player.UUID, player.Name)
	if err != nil {
		return empty, err
	}
	if player.SessionID != "" || requestID == "" || len(requestID) > 128 || strings.IndexFunc(requestID, unicode.IsControl) >= 0 {
		return empty, ErrInvalid
	}
	token := make([]byte, 16)
	if _, err := rand.Read(token); err != nil {
		return empty, err
	}
	selection := make(map[roomRef]bool, len(candidates))
	for _, c := range candidates {
		if _, exists := s.byRef[c.ref()]; !exists {
			return empty, ErrInvalid
		}
		selection[c.ref()] = true
	}
	args := []any{"join", id, strings.ToLower(player.UUID), player.Name, hex.EncodeToString(token),
		digest(id, requestID), "", ReservationTTL.Milliseconds(), ReplayWindow.Milliseconds()}
	ids := make([]string, 0, len(selection))
	for _, e := range s.rooms {
		if !selection[e.def.ref()] {
			continue
		}
		ids = append(ids, e.id)
		args = append(args, e.id, e.def.MaxPlayer, e.def.AllowAfterJoin, e.raw, e.policy, e.def.RequireHeartbeat)
	}
	args[6] = digest(ids...)
	values, err := s.run(ctx, args...)
	if err != nil {
		return empty, err
	}
	return parseSession(values[0])
}

func (s *Store) sessionOperation(ctx context.Context, op string, p Player) ([]any, error) {
	id, err := identity(p.UUID, p.Name)
	if err != nil || !sessionPattern.MatchString(p.SessionID) {
		return nil, ErrInvalid
	}
	return s.run(ctx, op, id, p.SessionID)
}

func (s *Store) Confirm(ctx context.Context, p Player) (Session, error) {
	values, err := s.sessionOperation(ctx, "confirm", p)
	if err != nil {
		return Session{}, err
	}
	return parseSession(values[0])
}

func (s *Store) Leave(ctx context.Context, p Player) (bool, error) {
	values, err := s.sessionOperation(ctx, "leave", p)
	if err != nil {
		return false, err
	}
	return values[0] == int64(1), nil
}

func (s *Store) sessions(ctx context.Context, uuid, name, server string, pending bool) ([]Session, error) {
	id, err := identity(uuid, name)
	if err != nil {
		return nil, err
	}
	values, err := s.run(ctx, "sessions", id, pending, server)
	if err != nil {
		return nil, err
	}
	sessions := make([]Session, 0, len(values))
	for _, v := range values {
		session, err := parseSession(v)
		if err != nil {
			return nil, err
		}
		sessions = append(sessions, session)
	}
	return sessions, nil
}

func (s *Store) Sessions(ctx context.Context, uuid, name string) ([]Session, error) {
	return s.sessions(ctx, uuid, name, "", false)
}

func (s *Store) PendingSessions(ctx context.Context, uuid, name, server string) ([]Session, error) {
	if server == "" {
		return nil, ErrInvalid
	}
	return s.sessions(ctx, uuid, name, server, true)
}

func (s *Store) SetStatus(ctx context.Context, d Definition, status int) error {
	return s.SetStatuses(ctx, []StatusUpdate{{d, status}}, 0)
}

type StatusUpdate struct {
	Room   Definition
	Status int
}

const MaxStatusTTLMillis = 86400000
const MaxStatusBatch = 100

func (s *Store) SetStatuses(ctx context.Context, updates []StatusUpdate, ttlMillis int64) error {
	if len(updates) == 0 || len(updates) > MaxStatusBatch || ttlMillis < 0 || ttlMillis > MaxStatusTTLMillis {
		return ErrInvalid
	}
	args := []any{"status", ttlMillis}
	seen := make(map[string]bool, len(updates))
	for _, u := range updates {
		e, ok := s.byRef[u.Room.ref()]
		if !ok {
			return ErrRoomNotFound
		}
		if u.Status < Waiting || u.Status > Offline || seen[e.id] {
			return ErrInvalid
		}
		seen[e.id] = true
		args = append(args, e.id, u.Status)
	}
	_, err := s.run(ctx, args...)
	return err
}

type ListOptions struct {
	WithPlayers, AvailableOnly, Best bool
	Status                           *int
	Page, Size                       int
}

type Page struct {
	Page      int    `json:"page"`
	Games     int    `json:"games"`
	Available int    `json:"available"`
	Game      []Room `json:"game"`
}

func (s *Store) read(ctx context.Context, defs []Definition, opt ListOptions, statsOnly bool) (Page, Stats, error) {
	if opt.Page < 1 || opt.Size < 1 || (opt.Status != nil && (*opt.Status < Waiting || *opt.Status > Offline)) {
		return Page{}, Stats{}, ErrInvalid
	}
	status := -1
	if opt.Status != nil {
		status = *opt.Status
	}
	// Lua numbers are doubles. Pages beyond the number of configured rooms
	// must clamp to the last page anyway, including int64-sized client input.
	args := []any{"read", opt.WithPlayers, opt.AvailableOnly, opt.Best, status, min(opt.Page, max(1, len(defs))), min(opt.Size, max(1, len(defs))), statsOnly}
	entries := make([]entry, 0, len(defs))
	for _, d := range defs {
		e, ok := s.byRef[d.ref()]
		if !ok {
			return Page{}, Stats{}, ErrInvalid
		}
		entries = append(entries, e)
		args = append(args, e.id, e.def.MaxPlayer, e.def.AllowAfterJoin, e.policy, e.def.RequireHeartbeat)
	}
	values, err := s.run(ctx, args...)
	if err != nil {
		return Page{}, Stats{}, err
	}
	page := Page{Page: int(values[0].(int64)), Games: int(values[1].(int64)), Available: int(values[2].(int64)), Game: make([]Room, 0, len(values)-6)}
	stats := Stats{Games: page.Games, Available: page.Available, Players: int(values[3].(int64)), Sessions: int(values[4].(int64)), Reserved: int(values[5].(int64))}
	for _, item := range values[6:] {
		row := item.([]any)
		e := entries[row[0].(int64)-1]
		r := Room{Definition: e.def, Status: int(row[1].(int64)), Online: int(row[2].(int64)), Reserved: int(row[3].(int64)), Players: []Player{}}
		for _, v := range row[4:] {
			var p Player
			if err := json.Unmarshal([]byte(v.(string)), &p); err != nil {
				return Page{}, Stats{}, err
			}
			r.Players = append(r.Players, p)
		}
		slices.SortFunc(r.Players, func(a, b Player) int { return strings.Compare(a.SessionID, b.SessionID) })
		page.Game = append(page.Game, r)
	}
	return page, stats, nil
}

// List takes counts and members on a single Redis snapshot, fetching player
// hashes only for rooms on the requested page. Supply Definitions order for
// stable ties in best-room results.
func (s *Store) List(ctx context.Context, defs []Definition, opt ListOptions) (Page, error) {
	page, _, err := s.read(ctx, defs, opt, false)
	return page, err
}

func (s *Store) RoomsSubset(ctx context.Context, defs []Definition, withPlayers bool) ([]Room, error) {
	page, err := s.List(ctx, defs, ListOptions{Page: 1, Size: max(1, len(defs)), WithPlayers: withPlayers})
	return page.Game, err
}

func (s *Store) Rooms(ctx context.Context, withPlayers bool) ([]Room, error) {
	return s.RoomsSubset(ctx, s.Definitions(), withPlayers)
}

func (s *Store) Stats(ctx context.Context) (Stats, error) {
	_, stats, err := s.read(ctx, s.Definitions(), ListOptions{Page: 1, Size: 1}, true)
	return stats, err
}
