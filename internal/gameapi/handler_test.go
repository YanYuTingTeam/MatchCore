package gameapi

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"matchcore/internal/roomstate"
)

const testSecret = "unit-test-only-secret-for-both-clients"
const testID = "12345678-0000-0000-0000-123456789abc"

type testAPI struct {
	mini     *miniredis.Miniredis
	one, two http.Handler
}

func newAPI(t *testing.T) testAPI {
	t.Helper()
	store := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: store.Addr(), MaxRetries: -1})
	t.Cleanup(func() { client.Close() })
	state, err := roomstate.New(client, "test:", []roomstate.Definition{
		{Proxy: "0", Group: "bed/solo", Game: "a", Server: "alpha", Name: "A", MaxPlayer: 1, MinPlayer: 1},
		{Proxy: "0", Group: "bed/solo", Game: "b", Server: "beta", Name: "B", MaxPlayer: 2, MinPlayer: 1},
		{Proxy: "0", Group: "lobby", Game: "c", Server: "gamma", Name: "C", MaxPlayer: 2, MinPlayer: 1, AllowAfterJoin: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	instance := func() http.Handler { return New(state, client, "test:", testSecret, 3*time.Second, 2) }
	return testAPI{store, instance(), instance()}
}

type envelope struct {
	Code  int             `json:"code"`
	Msg   string          `json:"msg"`
	Data  json.RawMessage `json:"data"`
	LogID string          `json:"logid"`
	T     int64           `json:"t"`
}

func request(t *testing.T, h http.Handler, action, body, bearer string, headers http.Header, want int) envelope {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/v1/game/"+action, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	for key, vs := range headers {
		for _, v := range vs {
			req.Header.Add(key, v)
		}
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var out envelope
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	wantCode := want
	if want == 200 {
		wantCode = 0
	}
	if rec.Code != want || out.Code != wantCode || out.LogID == "" || out.T <= 0 {
		t.Fatalf("%s: HTTP=%d, body=%s want %d", action, rec.Code, rec.Body.String(), want)
	}
	if want != 200 && (string(out.Data) != "null" || out.Msg == "") {
		t.Fatalf("invalid error body %s", rec.Body)
	}
	return out
}

func signed(stamp int64, nonce string, raw string) http.Header {
	s := strconv.FormatInt(stamp, 10)
	sig := sign([]byte(testSecret), "POST", "/v1/game/authorization", s, nonce, []byte(raw))
	return http.Header{"X-MatchCore-Timestamp": {s}, "X-MatchCore-Nonce": {nonce}, "X-MatchCore-Signature": {hex.EncodeToString(sig)}}
}

func obtainToken(t *testing.T, h http.Handler, hdr http.Header) string {
	t.Helper()
	reply := request(t, h, "authorization", "{}", "", hdr, 200)
	var auth struct {
		Token     string
		ExpiresAt int64
	}
	if err := json.Unmarshal(reply.Data, &auth); err != nil || !lowerHex(auth.Token, 64) || auth.ExpiresAt < reply.T {
		t.Fatal("invalid authorization result", err, string(reply.Data))
	}
	return auth.Token
}

func TestSignedAuthorizationAndSharedExpiry(t *testing.T) {
	want := "5c943a325cef4699806b1d124db080954ffbbc641706da0e5a3c1a1aeef3db24"
	vector := signed(1700000000000, "000102030405060708090a0b0c0d0e0f", "{}")
	if got := vector["X-MatchCore-Signature"][0]; got != want {
		t.Fatalf("Go/Java HMAC vector: %s", got)
	}
	api := newAPI(t)
	headers := signed(time.Now().UnixMilli(), "000102030405060708090a0b0c0d0e0f", "{}")
	request(t, api.one, "authorization", "{ }", "", headers, 401)
	token := obtainToken(t, api.one, headers)
	request(t, api.two, "authorization", "{}", "", headers, 401)
	request(t, api.one, "authorization", "{}", "", vector, 401)
	request(t, api.two, "info", "{}", token, nil, 200)
	api.mini.FastForward(3 * time.Second)
	request(t, api.one, "info", "{}", token, nil, 401)
}

func TestRoomQueriesAndOverlappingPlayerSessions(t *testing.T) {
	api := newAPI(t)
	token := obtainToken(t, api.one, signed(time.Now().UnixMilli(), "101102030405060708090a0b0c0d0e0f", "{}"))
	call := func(action, body string, want int) json.RawMessage {
		t.Helper()
		return request(t, api.two, action, body, token, nil, want).Data
	}
	player := `{"uuid":"` + testID + `","name":"Test"}`
	join := func(game, key string) roomstate.Session {
		t.Helper()
		var s roomstate.Session
		out := call("join", fmt.Sprintf(`{"player":%s,"group":["bed"],"game":[%q],"requestid":%q}`, player, game, key), 200)
		if err := json.Unmarshal(out, &s); err != nil || !lowerHex(s.Player.SessionID, 32) || s.Room.Game != game {
			t.Fatalf("%v: %s", err, out)
		}
		return s
	}
	sessBody := func(s roomstate.Session) string {
		p, err := json.Marshal(s.Player)
		if err != nil {
			t.Fatal(err)
		}
		return `{"player":` + string(p) + `}`
	}
	a := join("a", "first")
	pp := `{"player":` + player + `}`
	if out := string(call("player", pp, 200)); out != `{"sessions":[]}` {
		t.Fatal(out)
	}
	call("online", sessBody(a), 404)
	if out := string(call("pending", `{"player":`+player+`,"server":"alpha"}`, 200)); !strings.Contains(out, a.Player.SessionID) {
		t.Fatal(out)
	}
	call("confirm", sessBody(a), 200)
	if join("a", "first").Player.SessionID != a.Player.SessionID {
		t.Fatal("replay created another membership")
	}
	b := join("b", "second")
	call("confirm", sessBody(b), 200)
	call("online", sessBody(b), 200)
	serverRooms := string(call("info?player=false", `{"proxy":["0"],"server":["beta"]}`, 200))
	if !strings.Contains(serverRooms, `"games":1`) || !strings.Contains(serverRooms, `"game":"b"`) {
		t.Fatal(serverRooms)
	}
	out := string(call("player", pp, 200))
	if a.Player.SessionID == b.Player.SessionID || !strings.Contains(out, a.Player.SessionID) || !strings.Contains(out, b.Player.SessionID) {
		t.Fatal(out)
	}
	var page struct {
		Page, Games, Available int
		Game                   []roomstate.Room
	}
	if err := json.Unmarshal(call("info?p=9&t=1&player=false", `{"group":["bed"]}`, 200), &page); err != nil {
		t.Fatal(err)
	}
	if page.Page != 2 || page.Games != 2 || page.Available != 1 || len(page.Game) != 1 || page.Game[0].Game != "b" || page.Game[0].Players == nil || len(page.Game[0].Players) != 0 {
		t.Fatal(page)
	}
	if err := json.Unmarshal(call("best?t=1", "{}", 200), &page); err != nil || page.Game[0].Game != "b" || page.Game[0].Players[0] != b.Player {
		t.Fatal(page, err)
	}
	call("status", `{"proxy":"0","group":"bed/solo","game":"b","status":1}`, 200)
	if out := string(call("available?status=1", "{}", 200)); !strings.Contains(out, `"game":[]`) {
		t.Fatal(out)
	}
	if out := string(call("offline", sessBody(a), 200)); out != `{"removed":true}` {
		t.Fatal(out)
	}
	if out := string(call("leave", sessBody(a), 200)); out != `{"removed":false}` {
		t.Fatal(out)
	}
	if out := string(call("player", pp, 200)); strings.Contains(out, a.Player.SessionID) || !strings.Contains(out, b.Player.SessionID) {
		t.Fatal(out)
	}
	if out := string(call("stats", "{}", 200)); !strings.Contains(out, `"sessions":1`) || !strings.Contains(out, `"players":1`) {
		t.Fatal(out)
	}
	call("info?t=3", "{}", 400)
	call("info?player=true&player=false", "{}", 400)
	call("info", `{}{}`, 400)
	call("leave", pp, 400)
	call("status", `{"game":"b"}`, 400)
}

func TestBatchHeartbeatIsAtomic(t *testing.T) {
	api := newAPI(t)
	token := obtainToken(t, api.one, signed(time.Now().UnixMilli(), "901102030405060708090a0b0c0d0e0f", "{}"))
	a := `{"proxy":"0","group":"bed/solo","game":"a","status":2}`
	b := `{"proxy":"0","group":"bed/solo","game":"b","status":1}`
	write := func(body string, want int) json.RawMessage {
		t.Helper()
		return request(t, api.one, "status", body, token, nil, want).Data
	}
	write(`{"ttlms":100,"rooms":[`+a+`,`+strings.Replace(b, `"b"`, `"unknown"`, 1)+`]}`, 404)
	check := func(want int) {
		t.Helper()
		var page roomstate.Page
		body := request(t, api.two, "info", `{"game":["a"]}`, token, nil, 200).Data
		if err := json.Unmarshal(body, &page); err != nil || len(page.Game) != 1 || page.Game[0].Status != want {
			t.Fatalf("status %s want %d", body, want)
		}
	}
	check(roomstate.Waiting)
	if out := string(write(`{"ttlms":100,"rooms":[`+a+`,`+b+`]}`, 200)); out != `{"updated":2}` {
		t.Fatal(out)
	}
	check(roomstate.Closed)
	api.mini.FastForward(100 * time.Millisecond)
	check(roomstate.Offline)
	for _, v := range []string{"0", "-1", "99999999999", "null"} {
		write(`{"ttlms":`+v+`,"rooms":[`+a+`]}`, 400)
	}
	write(`{"rooms":[`+a+`,`+a+`]}`, 400)
	write(`{"rooms":[]}`, 400)
	write(a, 200)
	check(roomstate.Closed)
}
