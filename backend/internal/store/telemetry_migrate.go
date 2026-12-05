package store

import "database/sql"

// migrateTelemetry adds Operator.AcceptedModalities (PRAGMA user_version 8): one JSON array column, the
// same convention source_cluster_ids already uses for a list that is read and written whole (see
// acceptedModalitiesJSON). Existing rows get an empty list, which Operator.AcceptedModalities's own
// comment says means "accepts everything" - the only behaviour an operator could have before this column
// existed, so nothing changes for it.
func migrateTelemetry(db *sql.DB) error {
	return migrateStep(db, 8, func(tx *sql.Tx) error {
		has, err := hasColumn(tx, "operators", "accepted_modalities")
		if err != nil {
			return err
		}
		if !has {
			if _, err := tx.Exec(`ALTER TABLE operators ADD COLUMN accepted_modalities TEXT NOT NULL DEFAULT '[]'`); err != nil {
				return err
			}
		}
		return nil
	})
}
