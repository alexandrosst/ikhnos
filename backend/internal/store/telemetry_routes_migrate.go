package store

import "database/sql"

// migrateTelemetryRoutes adds a telemetry intent's per-signal-type destinations (PRAGMA user_version 13): one
// JSON object column, modality -> Destination, read and written whole like the intent's own destination.
// Existing rows get an empty object - an intent from before routes existed sends every signal to its one
// destination, which is exactly what an empty map still means.
func migrateTelemetryRoutes(db *sql.DB) error {
	return migrateStep(db, 13, func(tx *sql.Tx) error {
		has, err := hasColumn(tx, "telemetry_intents", "routes")
		if err != nil {
			return err
		}
		if !has {
			if _, err := tx.Exec(`ALTER TABLE telemetry_intents ADD COLUMN routes TEXT NOT NULL DEFAULT '{}'`); err != nil {
				return err
			}
		}
		return nil
	})
}
