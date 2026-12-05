package store

import "database/sql"

// migrateOperatorExposure adds how a regional operator's Service was exposed when it was created (PRAGMA
// user_version 15). Existing rows get an empty one, which means "not recorded": nothing was ever asked of them.
func migrateOperatorExposure(db *sql.DB) error {
	return migrateStep(db, 15, func(tx *sql.Tx) error {
		has, err := hasColumn(tx, "operators", "exposure")
		if err != nil {
			return err
		}
		if !has {
			if _, err := tx.Exec(`ALTER TABLE operators ADD COLUMN exposure TEXT NOT NULL DEFAULT ''`); err != nil {
				return err
			}
		}
		return nil
	})
}
