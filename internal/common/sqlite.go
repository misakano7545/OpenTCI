package common

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"

	_ "modernc.org/sqlite"
)

// OpenSQLite opens a WAL SQLite database with busy timeout and a single
// connection (all OpenTCI services use short transactions and this avoids
// SQLITE_BUSY storms on low-memory machines).
func OpenSQLite(path string) (*sql.DB, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return nil, err
	}
	dsn := fmt.Sprintf("file:%s?_pragma=busy_timeout(10000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)", filepath.ToSlash(path))
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

// ExecScript runs a multi-statement SQL script.
func ExecScript(db *sql.DB, script string) error {
	_, err := db.Exec(script)
	return err
}

// EnsureSchema applies script only on an empty database, since the generated
// DDL is not idempotent.
func EnsureSchema(db *sql.DB, script string) error {
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type='table'`).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return nil
	}
	_, err := db.Exec(script)
	return err
}
