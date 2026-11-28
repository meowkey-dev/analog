package store

import (
	"database/sql"
	"fmt"
)

// migrations[i] takes a database from PRAGMA user_version i to i+1.
//
// schema.sql is applied only to an empty database, so before this existed an
// amendment that changed the schema silently never reached a database created
// under the old one. Each step is the historical DDL, written out rather than
// derived from schema.sql: a later amendment must not change what an earlier step
// produced. A fresh database starts at the latest version (schema.sql sets it).
var migrations = []string{
	// 0 -> 1, contract 0.9.0: the event CHECK gains notification.sent. SQLite
	// cannot alter a CHECK constraint, so the table is rebuilt with its rows. Nothing
	// references event, so renaming it out of the way touches no other table.
	`ALTER TABLE event RENAME TO event_v0;
CREATE TABLE event (
  space_id    TEXT NOT NULL REFERENCES space(id) ON DELETE CASCADE,
  seq         INTEGER NOT NULL,
  ts          TEXT NOT NULL,
  type        TEXT NOT NULL CHECK (type IN (
                'space.created','space.deleted',
                'card.created','card.updated','card.moved','card.deleted',
                'link.created','link.deleted',
                'annotation.created','annotation.resolved',
                'notification.sent')),
  subject_id  TEXT NOT NULL,
  actor       TEXT NOT NULL,                -- 'human' or the agent's name
  actor_kind  TEXT NOT NULL CHECK (actor_kind IN ('human','agent')),
  payload     TEXT,                         -- JSON; type-specific, see contracts
  PRIMARY KEY (space_id, seq)
);
INSERT INTO event (space_id, seq, ts, type, subject_id, actor, actor_kind, payload)
  SELECT space_id, seq, ts, type, subject_id, actor, actor_kind, payload FROM event_v0;
DROP TABLE event_v0;`,
}

// SchemaVersion is the user_version a database is at once migrated.
func SchemaVersion() int { return len(migrations) }

// migrate brings an existing database up to SchemaVersion, one transaction per
// step, so a failure leaves it at the last version that completed.
func migrate(db *sql.DB) error {
	var version int
	if err := db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version > len(migrations) {
		// An older binary on a newer database could write rows the newer schema's
		// rules forbid. Refusing is the loud failure; upgrading is the fix.
		return fmt.Errorf("database schema version %d is newer than this build's %d;"+
			" upgrade analog-server", version, len(migrations))
	}
	for ; version < len(migrations); version++ {
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(migrations[version]); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("migrating schema %d -> %d: %w", version, version+1, err)
		}
		// user_version is in the database header, which a transaction covers: the
		// step and its version number commit or roll back together.
		if _, err := tx.Exec(fmt.Sprintf("PRAGMA user_version = %d", version+1)); err != nil {
			_ = tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}
