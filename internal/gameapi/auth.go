package gameapi

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
)

const clockSkew = 30 * time.Second

// The same shared store accepts a nonce at most once, including across replicas.
var issueToken = redis.NewScript(`
if redis.call('SET', KEYS[1], '1', 'PX', ARGV[1], 'NX') == false then return 0 end
redis.call('SET', KEYS[2], '1', 'PX', ARGV[2])
return 1
`)

func randomHex(size int) string {
	b := make([]byte, size)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func digest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func singleHeader(r *http.Request, name string) string {
	values := r.Header.Values(name)
	if len(values) != 1 {
		return ""
	}
	return values[0]
}

func lowerHex(text string, length int) bool {
	if len(text) != length {
		return false
	}
	for _, c := range text {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func (h *handler) tokenKey(token string) string {
	return h.prefix + "game:auth:token:" + digest([]byte(token))
}

func sign(secret []byte, method, uri, stamp, nonce string, raw []byte) []byte {
	canonical := strings.Join([]string{method, uri, stamp, nonce, digest(raw)}, "\n")
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(canonical))
	return mac.Sum(nil)
}

func (h *handler) authorize(r *http.Request, raw []byte) (any, error) {
	stamp := singleHeader(r, "X-MatchCore-Timestamp")
	nonce := singleHeader(r, "X-MatchCore-Nonce")
	signature := singleHeader(r, "X-MatchCore-Signature")
	ms, err := strconv.ParseInt(stamp, 10, 64)
	now := time.Now()
	if err != nil || strconv.FormatInt(ms, 10) != stamp || ms < now.Add(-clockSkew).UnixMilli() ||
		ms > now.Add(clockSkew).UnixMilli() || !lowerHex(nonce, 32) || !lowerHex(signature, 64) {
		return nil, errUnauthorized
	}
	actual, _ := hex.DecodeString(signature)
	if !hmac.Equal(actual, sign(h.secret, r.Method, r.URL.RequestURI(), stamp, nonce, raw)) {
		return nil, errUnauthorized
	}
	var empty struct{}
	if err := decode(raw, &empty); err != nil {
		return nil, err
	}
	token := randomHex(32)
	// A timestamp may be up to clockSkew ahead, so retain the nonce through both windows.
	created, err := issueToken.Run(r.Context(), h.redis, []string{h.prefix + "game:auth:nonce:" + nonce, h.tokenKey(token)},
		(2*clockSkew + time.Second).Milliseconds(), h.ttl.Milliseconds()).Int()
	if err != nil {
		return nil, err
	}
	if created == 0 {
		return nil, errUnauthorized
	}
	return struct {
		Token     string `json:"token"`
		ExpiresAt int64  `json:"expiresAt"`
	}{token, now.Add(h.ttl).UnixMilli()}, nil
}

func (h *handler) authenticate(r *http.Request) error {
	token, ok := strings.CutPrefix(singleHeader(r, "Authorization"), "Bearer ")
	if !ok || !lowerHex(token, 64) {
		return errUnauthorized
	}
	n, err := h.redis.Exists(r.Context(), h.tokenKey(token)).Result()
	if err != nil {
		return err
	}
	if n != 1 {
		return errUnauthorized
	}
	return nil
}
