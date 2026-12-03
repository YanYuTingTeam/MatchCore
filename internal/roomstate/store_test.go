package roomstate

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

var player = Player{UUID: "12345678-1234-1234-1234-123456789abc", Name: "Player"}

func room(game string, max int) Definition {
	return Definition{Proxy: "0", Group: "sky", Game: game, Server: "server-" + game, Name: game, MinPlayer: 1, MaxPlayer: max}
}

func stores(t *testing.T, addr string, defs ...Definition) (*Store, *Store) {
	t.Helper()
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		t.Fatal(err)
	}
	prefix := "matchcore-test:" + hex.EncodeToString(nonce[:]) + ":"
	open := func() *Store {
		client := redis.NewClient(&redis.Options{Addr: addr, MaxRetries: -1})
		t.Cleanup(func() { _ = client.Close() })
		s, err := New(client, prefix, defs)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	a, b := open(), open()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		// Collect the isolated test namespace before removing any keys.
		var cursor uint64
		var all []string
		for {
			keys, next, err := a.client.Scan(ctx, cursor, prefix+"*", 512).Result()
			if err != nil {
				t.Error(err)
				return
			}
			all = append(all, keys...)
			cursor = next
			if cursor == 0 {
				break
			}
		}
		if len(all) > 0 {
			if err := a.client.Del(ctx, all...).Err(); err != nil {
				t.Error(err)
			}
		}
	})
	return a, b
}

func TestConcurrentClients(t *testing.T) {
	runContention(t, miniredis.RunT(t).Addr())
}

func TestRealRedisContention(t *testing.T) {
	addr := os.Getenv("MATCHCORE_TEST_REDIS_ADDR")
	if addr == "" {
		t.Skip("set MATCHCORE_TEST_REDIS_ADDR to exercise a standalone Redis primary")
	}
	runContention(t, addr)
	runSessions(t, addr)
}

func runContention(t *testing.T, addr string) {
	t.Helper()
	ctx := context.Background()
	a, b := stores(t, addr, room("last", 1))
	clients := []*Store{a, b}
	var gained atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 64; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			s := clients[i%2]
			p := Player{UUID: fmt.Sprintf("00000000-0000-0000-0000-%012x", i), Name: "Contestant"}
			res, err := s.Join(ctx, s.Definitions(), p, fmt.Sprint(i))
			if errors.Is(err, ErrNoRoom) {
				return
			}
			if err != nil {
				t.Error(err)
				return
			}
			gained.Add(1)
			if _, err := s.Confirm(ctx, res.Player); err != nil {
				t.Error(err)
			}
		}(i)
	}
	wg.Wait()
	if gained.Load() != 1 {
		t.Fatalf("got %d successes for one seat", gained.Load())
	}
	st, err := b.Stats(ctx)
	if err != nil || st != (Stats{Games: 1, Players: 1, Sessions: 1}) {
		t.Fatalf("stats %+v %v", st, err)
	}
	out, err := b.List(ctx, b.Definitions(), ListOptions{Page: 91, Size: 10, WithPlayers: true})
	if err != nil || out.Page != 1 || len(out.Game) != 1 || len(out.Game[0].Players) != 1 {
		t.Fatalf("list %+v %v", out, err)
	}
}

func TestSessionsAndDelayedDisconnect(t *testing.T) {
	runSessions(t, miniredis.RunT(t).Addr())
}

func runSessions(t *testing.T, addr string) {
	t.Helper()
	ctx := context.Background()
	x, y := room("a", 2), room("b", 2)
	s, b := stores(t, addr, x, y)
	a, err := s.Join(ctx, []Definition{x}, player, "first")
	if err != nil {
		t.Fatal(err)
	}
	retry, err := b.Join(ctx, []Definition{x}, player, "first")
	if err != nil || retry != a {
		t.Fatalf("retry %+v %v", retry, err)
	}
	_, err = b.Join(ctx, []Definition{y}, player, "first")
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("changed target: %v", err)
	}
	pending, err := s.PendingSessions(ctx, player.UUID, player.Name, x.Server)
	if err != nil || len(pending) != 1 || pending[0] != a {
		t.Fatalf("pending %+v %v", pending, err)
	}
	other, err := s.PendingSessions(ctx, player.UUID, player.Name, y.Server)
	if err != nil || len(other) != 0 {
		t.Fatalf("wrong server: %+v %v", other, err)
	}
	confirmed, err := s.Sessions(ctx, player.UUID, player.Name)
	if err != nil || len(confirmed) != 0 {
		t.Fatalf("pending reported online: %+v %v", confirmed, err)
	}
	if _, err = s.Confirm(ctx, a.Player); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Confirm(ctx, a.Player); err != nil {
		t.Fatal(err)
	}
	c, err := s.Join(ctx, []Definition{y}, player, "second")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Confirm(ctx, c.Player); err != nil {
		t.Fatal(err)
	}
	confirmed, err = s.Sessions(ctx, player.UUID, player.Name)
	if err != nil || len(confirmed) != 2 {
		t.Fatalf("concurrent memberships: %+v %v", confirmed, err)
	}
	st, err := s.Stats(ctx)
	if err != nil || st.Players != 1 || st.Sessions != 2 || st.Reserved != 0 {
		t.Fatalf("multiple sessions stats: %+v %v", st, err)
	}
	wrong := a.Player
	wrong.Name = "SomeoneElse"
	if left, err := b.Leave(ctx, wrong); err != nil || left {
		t.Fatalf("wrong identity: %v %v", left, err)
	}
	if left, err := s.Leave(ctx, a.Player); err != nil || !left {
		t.Fatalf("leave %v %v", left, err)
	}
	if left, err := b.Leave(ctx, a.Player); err != nil || left {
		t.Fatalf("late leave %v %v", left, err)
	}
	if _, err := s.Join(ctx, []Definition{x}, player, "first"); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("replay after leave: %v", err)
	}
	rejoined, err := s.Join(ctx, []Definition{x}, player, "third")
	if err != nil || rejoined.Player.SessionID == a.Player.SessionID {
		t.Fatalf("rejoin %+v %v", rejoined, err)
	}
	if _, err = s.Confirm(ctx, rejoined.Player); err != nil {
		t.Fatal(err)
	}
	if left, err := b.Leave(ctx, a.Player); err != nil || left {
		t.Fatalf("old session affected new one")
	}
	confirmed, err = s.Sessions(ctx, player.UUID, player.Name)
	if err != nil || len(confirmed) != 2 {
		t.Fatalf("lost session: %+v %v", confirmed, err)
	}
}

func TestReplicaConfigAndPagedSelection(t *testing.T) {
	ctx := context.Background()
	x, y, z := room("a", 2), room("b", 2), room("c", 1)
	s, _ := stores(t, miniredis.RunT(t).Addr(), z, x, y)
	seat, err := s.Join(ctx, []Definition{y}, player, "pending")
	if err != nil {
		t.Fatal(err)
	}
	if err = s.SetStatus(ctx, z, Closed); err != nil {
		t.Fatal(err)
	}
	page, err := s.List(ctx, s.Definitions(), ListOptions{Page: 1, Size: 1, Best: true})
	if err != nil || page.Games != 2 || page.Available != 2 || page.Game[0].Game != "b" {
		t.Fatalf("room ranking %+v %v", page, err)
	}
	page, err = s.List(ctx, s.Definitions(), ListOptions{Page: 100000000, Size: 1, Best: true})
	if err != nil || page.Page != 2 || page.Game[0].Game != "a" {
		t.Fatalf("clamped last page %+v %v", page, err)
	}
	running := Running
	page, err = s.List(ctx, s.Definitions(), ListOptions{Page: 33, Size: 1, Status: &running})
	if err != nil || page.Page != 1 || len(page.Game) != 0 {
		t.Fatalf("empty page %+v %v", page, err)
	}

	changed := y
	changed.MaxPlayer = 20
	b, err := New(s.client, strings.TrimSuffix(s.prefix, "roomstate:"), []Definition{changed})
	if err != nil {
		t.Fatal(err)
	}
	p := player
	p.Name = "RenamedPlayer"
	if _, err = b.Join(ctx, b.Definitions(), p, "other"); !errors.Is(err, ErrConfigMismatch) {
		t.Fatalf("mixed capacity: %v", err)
	}
	if _, err = b.Rooms(ctx, false); !errors.Is(err, ErrConfigMismatch) {
		t.Fatalf("mixed read: %v", err)
	}
	if _, err = s.Leave(ctx, seat.Player); err != nil {
		t.Fatal(err)
	}
	if _, err = b.Join(ctx, b.Definitions(), p, "other"); err != nil {
		t.Fatalf("drained room did not adopt new capacity: %v", err)
	}
}

func TestReservationExpiresAndStatusClosesRoom(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	r := miniredis.RunT(t)
	r.SetTime(now)
	x, y := room("x", 1), room("y", 1)
	y.AllowAfterJoin = true
	s, _ := stores(t, r.Addr(), x, y)
	a, err := s.Join(ctx, []Definition{x}, player, "first")
	if err != nil {
		t.Fatal(err)
	}
	st, err := s.Stats(ctx)
	if err != nil || st.Reserved != 1 || st.Players != 0 || st.Available != 1 {
		t.Fatalf("reservation stats: %+v %v", st, err)
	}
	r.FastForward(ReservationTTL + time.Second)
	r.SetTime(now.Add(ReservationTTL + time.Second))
	if _, err = s.Confirm(ctx, a.Player); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("confirmed expired session: %v", err)
	}
	if _, err = s.Join(ctx, []Definition{x}, player, "first"); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("reused expired request: %v", err)
	}
	if err = s.SetStatus(ctx, x, Running); err != nil {
		t.Fatal(err)
	}
	if err = s.SetStatus(ctx, y, Running); err != nil {
		t.Fatal(err)
	}
	got, err := s.Join(ctx, s.Definitions(), player, "new")
	if err != nil || got.Room != y {
		t.Fatalf("running admission %+v %v", got, err)
	}
	if err = s.SetStatus(ctx, y, Offline); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Confirm(ctx, got.Player); !errors.Is(err, ErrNoRoom) {
		t.Fatalf("confirmed offline room: %v", err)
	}
	st, err = s.Stats(ctx)
	if err != nil || st.Available != 0 || st.Reserved != 1 {
		t.Fatalf("status stats: %+v %v", st, err)
	}
}

func TestHeartbeatStatusExpiryAndRecovery(t *testing.T) {
	ctx := context.Background()
	r := miniredis.RunT(t)
	x, y := room("x", 3), room("y", 2)
	x.RequireHeartbeat = true
	s, peer := stores(t, r.Addr(), x, y)
	state := func(room Definition, want int) {
		t.Helper()
		rooms, err := peer.RoomsSubset(ctx, []Definition{room}, false)
		if err != nil || len(rooms) != 1 || rooms[0].Status != want {
			t.Fatalf("%s status: %+v %v, want %d", room.Game, rooms, err, want)
		}
	}
	state(x, Offline)
	state(y, Waiting)
	if _, err := s.Join(ctx, []Definition{x}, player, "before"); !errors.Is(err, ErrNoRoom) {
		t.Fatal(err)
	}
	report := func(ttl int64) {
		t.Helper()
		if err := s.SetStatuses(ctx, []StatusUpdate{{x, Waiting}, {y, Waiting}}, ttl); err != nil {
			t.Fatal(err)
		}
	}
	report(250)
	seat, err := s.Join(ctx, []Definition{x}, player, "after")
	if err != nil {
		t.Fatal(err)
	}
	r.FastForward(200 * time.Millisecond)
	report(250)
	r.FastForward(249 * time.Millisecond)
	state(x, Waiting)
	r.FastForward(time.Millisecond)
	state(x, Offline)
	state(y, Offline)
	best, err := peer.List(ctx, s.Definitions(), ListOptions{AvailableOnly: true, Best: true, Page: 1, Size: 10})
	if err != nil || len(best.Game) != 0 {
		t.Fatalf("offline rooms remained joinable: %+v %v", best, err)
	}
	if _, err = peer.Confirm(ctx, seat.Player); !errors.Is(err, ErrNoRoom) {
		t.Fatal("confirmed after heartbeat expiry", err)
	}
	report(250)
	if _, err = peer.Confirm(ctx, seat.Player); err != nil {
		t.Fatal(err)
	}
	if err := peer.SetStatus(ctx, x, Closed); err != nil {
		t.Fatal(err)
	}
	r.FastForward(2 * time.Second)
	state(x, Closed)
	state(y, Offline)
}

func TestRemovedRoomsStayAddressableUntilScopedLeave(t *testing.T) {
	ctx := context.Background()
	a, b := room("a", 2), room("b", 2)
	s, _ := stores(t, miniredis.RunT(t).Addr(), a, b)
	seat, err := s.Join(ctx, []Definition{b}, player, "drop-room")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Confirm(ctx, seat.Player); err != nil {
		t.Fatal(err)
	}
	newCatalog, err := New(s.client, strings.TrimSuffix(s.prefix, "roomstate:"), []Definition{a})
	if err != nil {
		t.Fatal(err)
	}
	stats, err := newCatalog.Stats(ctx)
	if err != nil || stats.Players != 0 || stats.Sessions != 0 {
		t.Fatalf("removed room leaked into catalog counts: %+v %v", stats, err)
	}
	found, err := newCatalog.Sessions(ctx, player.UUID, player.Name)
	if err != nil || len(found) != 1 || found[0] != seat {
		t.Fatalf("lost live membership: %+v %v", found, err)
	}
	if left, err := newCatalog.Leave(ctx, seat.Player); err != nil || !left {
		t.Fatalf("could not clean removed room: %v %v", left, err)
	}
}
