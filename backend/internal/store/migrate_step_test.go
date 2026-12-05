package store

import (
	"database/sql"
	"errors"
	"path/filepath"
	"strconv"
	"testing"
)

func openRawDB(t *testing.T, version int) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "m.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err := db.Exec(`CREATE TABLE t (n INTEGER)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`PRAGMA user_version = ` + strconv.Itoa(version)); err != nil {
		t.Fatal(err)
	}
	return db
}

func versionOf(t *testing.T, db *sql.DB) int {
	t.Helper()
	var v int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

// A migration step runs once, below its version, and raises the version with it; a repair step also runs at its version, for a
// draft of it, without changing the version; neither touches a newer database; and a step that fails leaves the version and
// its own changes as they were.
func TestMigrateStepRunsOnceAndAtomically(t *testing.T) {
	insert := func(tx *sql.Tx) error { _, err := tx.Exec(`INSERT INTO t VALUES (1)`); return err }
	rows := func(db *sql.DB) (n int) { db.QueryRow(`SELECT COUNT(*) FROM t`).Scan(&n); return }
	for _, c := range []struct {
		name       string
		repair     bool
		from, want int
		ran        bool
	}{
		{"below", false, 4, 5, true},
		{"at", false, 5, 5, false},
		{"newer", false, 6, 6, false},
		{"repair below", true, 4, 5, true},
		{"repair at", true, 5, 5, true},
		{"repair newer", true, 6, 6, false},
	} {
		db := openRawDB(t, c.from)
		step := migrateStep
		if c.repair {
			step = migrateRepairStep
		}
		if err := step(db, 5, insert); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if v := versionOf(t, db); v != c.want || (rows(db) == 1) != c.ran {
			t.Errorf("%s: version %d (want %d), step ran %v (want %v)", c.name, v, c.want, rows(db) == 1, c.ran)
		}
	}
	db := openRawDB(t, 4)
	boom := errors.New("boom")
	err := migrateStep(db, 5, func(tx *sql.Tx) error {
		if err := insert(tx); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) || versionOf(t, db) != 4 || rows(db) != 0 {
		t.Fatalf("a failed step: %v, version %d, %d rows; want the error, version 4 and nothing written", err, versionOf(t, db), rows(db))
	}
}
