package config

import (
	"errors"
	"strconv"
	"strings"
	"time"
)

type GameAPI struct {
	Directory string
	PathType  string
	Secret    string
	TokenTTL  time.Duration
	PageMax   int
}

type Database struct {
	Type, Address, Username, Password, Name string
	PoolSize                                int
}

var gameConfigKeys = map[string]bool{
	"REDIS_ADDRESS": true, "REDIS_USERNAME": true, "REDIS_PASSWORD": true, "REDIS_POOLSIZE": true,
	"DATABASE_TYPE": true, "DATABASE_ADDRESS": true, "DATABASE_USERNAME": true,
	"DATABASE_PASSWORD": true, "DATABASE_DATABASE": true, "DATABASE_POOLSIZE": true,
	"GAMES_PATH_TYPE": true, "GAMES_DIR": true, "GAMES_TOKEN_EXPIRE": true, "GAMES_PAGE_MAX": true,
	"SECURITY_SECRET": true,
}

func loadGameConfig(get func(string, string) string) (GameAPI, Database, error) {
	api := GameAPI{Directory: get("GAMES_DIR", "games"), PathType: get("GAMES_PATH_TYPE", "default"), Secret: get("SECURITY_SECRET", "")}
	db := Database{Type: get("DATABASE_TYPE", "pgsql"), Name: get("DATABASE_DATABASE", "matchcore"), Password: get("DATABASE_PASSWORD", "")}
	fail := func(message string) (GameAPI, Database, error) { return GameAPI{}, Database{}, errors.New(message) }
	if api.PathType != "default" && api.PathType != "proxy" || strings.TrimSpace(api.Directory) == "" {
		return fail("invalid GAMES_DIR or GAMES_PATH_TYPE")
	}
	if api.Secret != "" && (len(api.Secret) < 32 || strings.ContainsAny(api.Secret, "\r\n\x00")) {
		return fail("SECURITY_SECRET must contain at least 32 bytes and no line breaks")
	}
	ttl, err := strconv.Atoi(get("GAMES_TOKEN_EXPIRE", "3000"))
	if err != nil || ttl < 1 || ttl > 86400000 {
		return fail("GAMES_TOKEN_EXPIRE must be 1..86400000 milliseconds")
	}
	api.TokenTTL = time.Duration(ttl) * time.Millisecond
	api.PageMax, err = strconv.Atoi(get("GAMES_PAGE_MAX", "100"))
	if err != nil || api.PageMax < 1 || api.PageMax > 10000 {
		return fail("GAMES_PAGE_MAX must be 1..10000")
	}
	addr, user := "", ""
	switch db.Type {
	case "pgsql":
		addr, user = "localhost:5432", "postgres"
	case "mysql":
		addr, user = "localhost:3306", "root"
	case "h2":
		addr, user = "localhost:5435", "sa"
	default:
		return fail("DATABASE_TYPE must be pgsql, mysql or h2")
	}
	db.Address, db.Username = get("DATABASE_ADDRESS", addr), get("DATABASE_USERNAME", user)
	db.PoolSize, err = strconv.Atoi(get("DATABASE_POOLSIZE", "20"))
	if !validAddr(db.Address, false) || db.Name == "" || strings.ContainsAny(db.Name, "/\\;?\r\n\x00") || err != nil || db.PoolSize < 1 || db.PoolSize > 1024 {
		return fail("invalid database address, name or pool size")
	}
	return api, db, nil
}
