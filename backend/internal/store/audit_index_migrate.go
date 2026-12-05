package store

import "database/sql"

// migrateAuditIndex indexes the audit trail by organisation (PRAGMA user_version 18). ListAudit asks for one
// organisation's newest rows out of a table that every organisation shares and that is never pruned, so without
// it each poll walked backwards past everyone else's rows. The hash chain is untouched: it reads by id.
func migrateAuditIndex(db *sql.DB) error {
	return migrateStep(db, 18, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`CREATE INDEX IF NOT EXISTS audit_org ON audit(org_id, id)`); err != nil {
			return err
		}
		return nil
	})
}
