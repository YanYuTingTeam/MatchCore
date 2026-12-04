// Package api connects the configured catalogs, routes and legacy integrations.
package api

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"time"

	"github.com/redis/go-redis/v9"
	"matchcore/internal/config"
	"matchcore/internal/gameapi"
	"matchcore/internal/groups"
	"matchcore/internal/httpapi"
	"matchcore/internal/matching"
	"matchcore/internal/roomstate"
	"matchcore/internal/serverquery"
	"matchcore/public"
	"matchcore/src/catalog"
)

func New(ctx context.Context, cfg config.Config, base string, rdb *redis.Client) (http.Handler, *matching.Service, error) {
	mux := http.NewServeMux()
	var legacy *matching.Service
	if cfg.APIToken != "" {
		rules, err := groups.Load(resolve(base, cfg.GroupsFile))
		if err != nil {
			return nil, nil, err
		}
		if !rules.ValidNamespace(cfg.RedisPrefix) {
			return nil, nil, errors.New("Redis snapshot prefix overlaps a legacy room prefix")
		}
		legacy = matching.New(cfg, rules, rdb, serverquery.TCPClient{Timeout: cfg.RedisTimeout})
	}
	health := httpapi.New(cfg.APIToken, cfg.RedisTimeout, func(ctx context.Context) error { return rdb.Ping(ctx).Err() }, legacy)
	mux.Handle("GET /healthz", health)
	mux.Handle("GET /readyz", health)
	if legacy != nil {
		mux.Handle("/v1/", health)
	}
	if cfg.GameAPI.Secret != "" {
		rooms, err := catalog.Load(resolve(base, cfg.GameAPI.Directory), cfg.GameAPI.PathType)
		if err != nil {
			return nil, nil, err
		}
		state, err := roomstate.New(rdb, cfg.RedisPrefix, rooms)
		if err != nil {
			return nil, nil, err
		}
		dbctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		if err := catalog.Record(dbctx, cfg.Database, rooms); err != nil {
			return nil, nil, err
		}
		mux.Handle("/v1/game/", gameapi.New(state, rdb, cfg.RedisPrefix, cfg.GameAPI.Secret, cfg.GameAPI.TokenTTL, cfg.GameAPI.PageMax))
	}
	mux.HandleFunc("GET /{$}", public.Index)
	mux.HandleFunc("GET /docs/", public.Docs)
	return mux, legacy, nil
}

func resolve(base, path string) string {
	if filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(base, path)
}
