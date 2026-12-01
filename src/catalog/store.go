package catalog

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"time"

	"github.com/go-sql-driver/mysql"
	_ "github.com/lib/pq"
	"matchcore/internal/config"
	"matchcore/internal/roomstate"
)

// Record keeps one immutable copy of each deployed room catalog. Live slot and
// session transactions stay in Redis, so they do not span two databases.
func Record(ctx context.Context, cfg config.Database, rooms []roomstate.Definition) error {
	db, err := openCatalog(cfg)
	if err != nil {
		return err
	}
	defer db.Close()
	payload, err := json.Marshal(rooms)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(payload)
	version := hex.EncodeToString(sum[:])
	bodyType := "TEXT"
	insert := `INSERT INTO matchcore_catalog(version_id, rooms_json) VALUES ($1,$2) ON CONFLICT (version_id) DO NOTHING`
	switch cfg.Type {
	case "mysql":
		bodyType = "LONGTEXT"
		insert = `INSERT INTO matchcore_catalog(version_id, rooms_json) VALUES (?,?) ON DUPLICATE KEY UPDATE version_id=version_id`
	case "h2":
		bodyType = "CLOB"
		insert = `MERGE INTO matchcore_catalog(version_id, rooms_json) KEY(version_id) VALUES ($1,$2)`
	}
	ddl := "CREATE TABLE IF NOT EXISTS matchcore_catalog (version_id VARCHAR(64) PRIMARY KEY, rooms_json " + bodyType + " NOT NULL)"
	// PostgreSQL can report a concurrent catalog creation even with IF NOT
	// EXISTS. If the other replica created it, our idempotent insert is sufficient.
	_, ddlErr := db.ExecContext(ctx, ddl)
	if _, err = db.ExecContext(ctx, insert, version, string(payload)); err != nil {
		if ddlErr != nil {
			return errors.New("cannot initialize matchcore_catalog; check database address, credentials and schema permissions")
		}
		return errors.New("cannot save room configuration in matchcore_catalog")
	}
	return nil
}

func openCatalog(cfg config.Database) (*sql.DB, error) {
	var db *sql.DB
	var err error
	switch cfg.Type {
	case "mysql":
		dsn := mysql.NewConfig()
		dsn.User, dsn.Passwd, dsn.Net, dsn.Addr, dsn.DBName = cfg.Username, cfg.Password, "tcp", cfg.Address, cfg.Name
		dsn.Timeout = 5 * time.Second
		conn, err := mysql.NewConnector(dsn)
		if err != nil {
			return nil, errors.New("invalid MySQL connection settings")
		}
		db = sql.OpenDB(conn)
	case "pgsql", "h2":
		addr := url.URL{Scheme: "postgres", Host: cfg.Address, Path: "/" + cfg.Name, User: url.UserPassword(cfg.Username, cfg.Password)}
		q := url.Values{"connect_timeout": {"5"}}
		if cfg.Type == "h2" {
			q.Set("sslmode", "disable")
		} else {
			q.Set("sslmode", "prefer")
		}
		addr.RawQuery = q.Encode()
		db, err = sql.Open("postgres", addr.String())
	default:
		return nil, errors.New("unsupported catalog database")
	}
	if err != nil {
		return nil, errors.New("invalid catalog database connection")
	}
	db.SetMaxOpenConns(cfg.PoolSize)
	db.SetMaxIdleConns(cfg.PoolSize)
	return db, nil
}
