package catalog

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"matchcore/internal/config"
	"matchcore/internal/roomstate"
)

func TestPathResolutionAndOverrides(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "p1", "bw", "duo", "arena.yml")
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	write := func(extra string) {
		t.Helper()
		if err := os.WriteFile(path, []byte("name: 蓝队\nserver: bw-2\nminplayer: 2\nmaxplayer: 8\ndescribe: [a, b]\n"+extra), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("proxy: \"*auto*\"\ngroup: \"*auto*\"")
	for _, tc := range []struct{ mode, proxy, group string }{{"proxy", "p1", "bw/duo"}, {"default", "0", "p1/bw/duo"}} {
		rs, err := Load(dir, tc.mode)
		if err != nil || len(rs) != 1 {
			t.Fatalf("%v %v", rs, err)
		}
		if r := rs[0]; r.Proxy != tc.proxy || r.Group != tc.group || r.Game != "arena" || r.Describe != "a\nb" {
			t.Fatalf("%+v", r)
		}
	}
	write("proxy: elsewhere\ngroup: lobby")
	rs, err := Load(dir, "proxy")
	if err != nil || rs[0].Proxy != "elsewhere" || rs[0].Group != "lobby" {
		t.Fatal(rs, err)
	}
	write("misspelled: true")
	if _, err := Load(dir, "default"); err == nil {
		t.Fatal("unknown room field accepted")
	}
}

// Use an isolated database. Run once for each supported engine to exercise
// its real wire protocol, schema creation and repeated server startup.
func TestCatalogDatabase(t *testing.T) {
	engine := os.Getenv("MATCHCORE_TEST_DATABASE_TYPE")
	if engine == "" {
		t.Skip("isolated SQL database not configured")
	}
	cfg := config.Database{Type: engine, Address: os.Getenv("MATCHCORE_TEST_DATABASE_ADDRESS"), Username: os.Getenv("MATCHCORE_TEST_DATABASE_USERNAME"), Password: os.Getenv("MATCHCORE_TEST_DATABASE_PASSWORD"), Name: os.Getenv("MATCHCORE_TEST_DATABASE_NAME"), PoolSize: 2}
	rooms := []roomstate.Definition{{Name: "蓝队", Game: "arena", Proxy: "p", Group: "g", Server: "s", MinPlayer: 1, MaxPlayer: 16}}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for range 2 {
		if err := Record(ctx, cfg, rooms); err != nil {
			t.Fatal(err)
		}
	}
	db, err := openCatalog(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	body, _ := json.Marshal(rooms)
	hash := sha256.Sum256(body)
	query := "SELECT rooms_json FROM matchcore_catalog WHERE version_id = $1"
	if engine == "mysql" {
		query = "SELECT rooms_json FROM matchcore_catalog WHERE version_id = ?"
	}
	var stored string
	if err = db.QueryRowContext(ctx, query, hex.EncodeToString(hash[:])).Scan(&stored); err != nil || stored != string(body) {
		t.Fatalf("persisted catalog %q, error %v", stored, err)
	}
}
