package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDraftConfiguration(t *testing.T) {
	clearConfigEnv(t)
	path := filepath.Join(t.TempDir(), ".env")
	secret := strings.Repeat("s", 32)
	text := "SECURITY_SECRET=" + secret + "\nGAMES_PATH_TYPE=proxy\nREDIS_ADDRESS=localhost:6388\nREDIS_PASSWORD=fromfile\nDATABASE_TYPE=h2\n"
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MATCHCORE_REDIS_PASSWORD", "fromenv")
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.APIToken != "" || cfg.GameAPI.Secret != secret || cfg.GameAPI.TokenTTL != 3*time.Second || cfg.GameAPI.PageMax != 100 || cfg.GameAPI.PathType != "proxy" || cfg.Database.Address != "localhost:5435" || cfg.Database.Username != "sa" || cfg.RedisAddr != "localhost:6388" || cfg.RedisPassword != "fromenv" {
		t.Fatal("draft defaults or environment override incorrect")
	}
	for _, tc := range []struct{ key, value string }{{"SECURITY_SECRET", "short"}, {"DATABASE_TYPE", "sqlite"}, {"GAMES_PATH_TYPE", "other"}, {"GAMES_TOKEN_EXPIRE", "-1"}, {"GAMES_PAGE_MAX", "0"}, {"DATABASE_POOLSIZE", "x"}} {
		t.Run(tc.key, func(t *testing.T) {
			t.Setenv(tc.key, tc.value)
			if _, err := Load(path); err == nil {
				t.Fatal("accepted invalid setting")
			}
		})
	}
}
