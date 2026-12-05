package store

import "database/sql"

// migrateTOTPLastStep adds the last authenticator time step an account signed in with (PRAGMA user_version 22). A code is good for
// its own 30-second step and the one on either side of it, so without this the same code could be used again, by whoever saw it
// typed, for up to a minute and a half after it was. Existing rows get 0, which every real step is above: nothing was used yet.
//
// The column is looked for whatever the version says, so that a database a draft of version 22 wrote without it gets it too; the
// version is set only when it is below 22.
func migrateTOTPLastStep(db *sql.DB) error {
	var v int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil {
		return err
	}
	if v > 22 {
		return nil // (a newer build's database is refused before this runs; nothing here is its to change)
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	has, err := hasColumn(tx, "users", "totp_last_step")
	if err != nil {
		return err
	}
	if !has {
		if _, err := tx.Exec(`ALTER TABLE users ADD COLUMN totp_last_step INTEGER NOT NULL DEFAULT 0`); err != nil {
			return err
		}
	}
	if v < 22 {
		if _, err := tx.Exec(`PRAGMA user_version = 22`); err != nil {
			return err
		}
	}
	return tx.Commit()
}
