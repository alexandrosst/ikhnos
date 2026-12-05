package store

import "database/sql"

// migrateOperatorLabels adds a regional operator's labels (PRAGMA user_version 12): one JSON array column of
// {Key, Value} pairs, read and written whole like source_cluster_ids. Existing rows get an empty list - an
// operator created before labels existed was installed without any, and nothing here can change what its
// running collector stamps.
func migrateOperatorLabels(db *sql.DB) error {
	return migrateStep(db, 12, func(tx *sql.Tx) error {
		has, err := hasColumn(tx, "operators", "labels")
		if err != nil {
			return err
		}
		if !has {
			if _, err := tx.Exec(`ALTER TABLE operators ADD COLUMN labels TEXT NOT NULL DEFAULT '[]'`); err != nil {
				return err
			}
		}
		return nil
	})
}
