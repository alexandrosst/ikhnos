package store

import "database/sql"

// migrateOperatorAddress adds a regional operator's advertised address (PRAGMA user_version 14): the host:port
// other clusters reach its receiver at. Existing rows get an empty one, which keeps meaning "only reachable by
// its in-cluster name", exactly what every command built for them assumed before the address existed.
func migrateOperatorAddress(db *sql.DB) error {
	return migrateStep(db, 14, func(tx *sql.Tx) error {
		has, err := hasColumn(tx, "operators", "address")
		if err != nil {
			return err
		}
		if !has {
			if _, err := tx.Exec(`ALTER TABLE operators ADD COLUMN address TEXT NOT NULL DEFAULT ''`); err != nil {
				return err
			}
		}
		return nil
	})
}
