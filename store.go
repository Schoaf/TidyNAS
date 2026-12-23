package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sync"

	_ "modernc.org/sqlite"
)

// migrations are applied in order, each one once. Never change a released one.
var migrations = []string{`
	CREATE TABLE settings (key TEXT PRIMARY KEY, value TEXT NOT NULL);
	CREATE TABLE files (
		id INTEGER PRIMARY KEY,
		path TEXT NOT NULL UNIQUE,
		size INTEGER NOT NULL,
		mtime INTEGER NOT NULL,
		scan INTEGER NOT NULL,
		sample TEXT NOT NULL DEFAULT '',
		hash TEXT NOT NULL DEFAULT ''
	);
	CREATE INDEX files_size ON files (size, sample, hash);
`, `
	CREATE TABLE kept_groups (
		hash TEXT PRIMARY KEY,
		size INTEGER NOT NULL,
		paths TEXT NOT NULL,
		created INTEGER NOT NULL
	);
	CREATE TABLE folder_rules (
		id INTEGER PRIMARY KEY,
		first TEXT NOT NULL,
		second TEXT NOT NULL,
		created INTEGER NOT NULL,
		UNIQUE (first, second)
	);
`, `
	CREATE TABLE quarantine (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		batch TEXT NOT NULL,
		original TEXT NOT NULL,
		stored TEXT NOT NULL,
		size INTEGER NOT NULL,
		mtime INTEGER NOT NULL,
		hash TEXT NOT NULL,
		moved INTEGER NOT NULL,
		is_settled INTEGER NOT NULL
	);
	CREATE INDEX quarantine_batch ON quarantine (batch);
	CREATE TABLE reviewed (path TEXT PRIMARY KEY, version TEXT NOT NULL, batch TEXT NOT NULL);
	CREATE INDEX files_hash ON files (hash);
`, `
	-- The expression is the folder of the path, with a slash at the end.
	CREATE INDEX files_folder ON files (rtrim(path, replace(path, '/', '')));
	CREATE TABLE moves (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		batch TEXT NOT NULL,
		source TEXT NOT NULL,
		target TEXT NOT NULL,
		part TEXT NOT NULL,
		size INTEGER NOT NULL,
		mtime INTEGER NOT NULL,
		hash TEXT NOT NULL,
		is_settled INTEGER NOT NULL
	);
	CREATE INDEX moves_batch ON moves (batch);
`, `
	-- What was read from the content of a file. It counts only for the same version of the file.
	CREATE TABLE details (
		path TEXT PRIMARY KEY,
		version TEXT NOT NULL,
		maker TEXT NOT NULL,
		data TEXT NOT NULL,
		prints BLOB NOT NULL
	);
	CREATE TABLE similar (
		kind TEXT NOT NULL,
		number INTEGER NOT NULL,
		path TEXT NOT NULL,
		PRIMARY KEY (kind, number, path)
	) WITHOUT ROWID;
	CREATE TABLE similar_kept (
		id INTEGER PRIMARY KEY,
		versions TEXT NOT NULL,
		paths TEXT NOT NULL,
		created INTEGER NOT NULL,
		batch TEXT NOT NULL
	);
`, `
	CREATE TABLE clutter (path TEXT PRIMARY KEY, kind TEXT NOT NULL, score REAL NOT NULL);
`, `
	CREATE TABLE folders (path TEXT PRIMARY KEY, scan INTEGER NOT NULL);
	CREATE TABLE removed_folders (batch TEXT NOT NULL, path TEXT NOT NULL);
`, `
	ALTER TABLE folders ADD COLUMN project INTEGER NOT NULL DEFAULT 0;
`, `
	ALTER TABLE quarantine ADD COLUMN kept TEXT NOT NULL DEFAULT '';
`, `
	ALTER TABLE details ADD COLUMN problem TEXT NOT NULL DEFAULT '';
`}

type store struct {
	*sql.DB

	similarMutex sync.Mutex
	similarCache map[string][]cachedSimilar // by kind, nil when outdated
}

func openStore(folder string) (*store, error) {
	db, err := sql.Open("sqlite", "file:"+filepath.Join(folder, "tidynas.db")+
		"?_pragma=busy_timeout(30000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_txlock=immediate")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(4)
	s := &store{DB: db}
	if err := s.migrate(); err != nil {
		return nil, errors.Join(err, db.Close())
	}
	return s, nil
}

func (s *store) migrate() error {
	var version int
	if err := s.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	for ; version < len(migrations); version++ {
		err := s.transaction(func(tx *sql.Tx) error {
			if _, err := tx.Exec(migrations[version]); err != nil {
				return err
			}
			_, err := tx.Exec(fmt.Sprintf("PRAGMA user_version = %d", version+1))
			return err
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *store) transaction(work func(*sql.Tx) error) error {
	tx, err := s.Begin()
	if err != nil {
		return err
	}
	if err := work(tx); err != nil {
		return errors.Join(err, tx.Rollback())
	}
	return tx.Commit()
}

// setting reads a stored value into target, which stays as it is when nothing is stored.
func (s *store) setting(key string, target any) error {
	var value string
	err := s.QueryRow("SELECT value FROM settings WHERE key = ?", key).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return json.Unmarshal([]byte(value), target)
}

func (s *store) setSetting(key string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	_, err = s.Exec("INSERT INTO settings (key, value) VALUES (?, ?) ON CONFLICT (key) DO UPDATE SET value = excluded.value", key, string(data))
	return err
}
