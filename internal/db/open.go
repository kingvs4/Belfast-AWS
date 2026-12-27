// Package db is belfast's SQLite storage. The schema lives in numbered
// migrations/*.sql files, the queries in queries/*.sql, compiled to Go by sqlc
// (`make sqlc`); everything else in this package but open.go and types.go
// (column types sqlc maps to) is generated.
package db

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"os"
	"sort"
	"strconv"
	"strings"

	_ "modernc.org/sqlite"
)

//go:generate sqlc generate

//go:embed migrations/*.sql
var migrations embed.FS

// Store is the generated queries plus the connection they run on.
type Store struct {
	*Queries
	conn *sql.DB
}

// Open opens (creating it if needed) the database at path and applies the
// migrations it hasn't seen yet. Transactions take the write lock when they
// begin (_txlock=immediate): two commanders' requests that read then write
// the same rows (a guild's) wait on busy_timeout instead of one failing on
// a stale snapshot.
func Open(path string) (*Store, error) {
	// A private higher-version save must be rejected before writable connection
	// pragmas or extension schemas. Never lower user_version to force it open.
	if err := rejectNewerSave(path); err != nil {
		return nil, err
	}
	conn, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=busy_timeout(5000)&_txlock=immediate")
	if err != nil {
		return nil, err
	}
	if err := migrate(conn); err != nil {
		conn.Close()
		return nil, err
	}
	if err := createNewServerTaskSchema(conn); err != nil {
		conn.Close()
		return nil, err
	}
	if err := createCatTutorialSchema(conn); err != nil {
		conn.Close()
		return nil, err
	}
	if err := createCampaignBattleSchema(conn); err != nil {
		conn.Close()
		return nil, err
	}
	if err := createWorldBossSocialSchema(conn); err != nil {
		conn.Close()
		return nil, err
	}
	if err := createVoteTallySchema(conn); err != nil {
		conn.Close()
		return nil, err
	}
	return &Store{Queries: New(conn), conn: conn}, nil
}

// Close releases the database handles, including for isolated regression tests.
func (store *Store) Close() error { return store.conn.Close() }

// InTx runs fn in a transaction, committed if fn returns nil.
func (store *Store) InTx(ctx context.Context, fn func(*Queries) error) error {
	tx, err := store.conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(store.WithTx(tx)); err != nil {
		tx.Rollback()
		return err
	}
	return tx.Commit()
}

// migrate applies migrations/NNNN_*.sql in order, each in its own
// transaction, tracking the last applied number in PRAGMA user_version.
func migrate(conn *sql.DB) error {
	var version int
	if err := conn.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	names, err := fs.Glob(migrations, "migrations/*.sql")
	if err != nil {
		return err
	}
	sort.Strings(names)
	maximum, err := supportedSchemaVersion()
	if err != nil {
		return err
	}
	if version > maximum {
		return fmt.Errorf("database schema %d is newer than supported %d; save not migrated or downgraded", version, maximum)
	}
	for _, name := range names {
		number, err := strconv.Atoi(strings.SplitN(strings.TrimPrefix(name, "migrations/"), "_", 2)[0])
		if err != nil {
			return fmt.Errorf("migration %s: name must start with its number", name)
		}
		if number <= version {
			continue
		}
		script, err := migrations.ReadFile(name)
		if err != nil {
			return err
		}
		tx, err := conn.Begin()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(string(script)); err != nil {
			tx.Rollback()
			return fmt.Errorf("migration %s: %w", name, err)
		}
		// PRAGMA doesn't take parameters
		if _, err := tx.Exec(fmt.Sprintf("PRAGMA user_version = %d", number)); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

func supportedSchemaVersion() (int, error) {
	names, err := fs.Glob(migrations, "migrations/*.sql")
	if err != nil {
		return 0, err
	}
	maximum := 0
	for _, name := range names {
		number, err := strconv.Atoi(strings.SplitN(strings.TrimPrefix(name, "migrations/"), "_", 2)[0])
		if err != nil {
			return 0, fmt.Errorf("migration %s: name must start with its number", name)
		}
		maximum = max(maximum, number)
	}
	if maximum == 0 {
		return 0, fmt.Errorf("no supported database migrations")
	}
	return maximum, nil
}

func rejectNewerSave(path string) error {
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	maximum, err := supportedSchemaVersion()
	if err != nil {
		return err
	}
	conn, err := sql.Open("sqlite", "file:"+path+"?mode=ro&_pragma=query_only(1)")
	if err != nil {
		return err
	}
	defer conn.Close()
	var version int
	if err := conn.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version > maximum {
		return fmt.Errorf("database schema %d is newer than supported %d; refusing writable open, preserve the original save", version, maximum)
	}
	return nil
}
