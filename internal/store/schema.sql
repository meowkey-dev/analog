-- Analog v0.1 — storage schema
-- FROZEN CONTRACT. Changes go through WP0 only.
-- SQLite. Whole JSON Canvas nodes/edges are stored as blobs so this schema
-- does not need migrating when the canvas format or sp_* extensions change.

PRAGMA journal_mode = WAL;
PRAGMA foreign_keys = ON;
-- The schema's own version, so a database created before an amendment can be
-- migrated in place (note 7). Bumped only together with a migration in store.
PRAGMA user_version = 2;

CREATE TABLE space (
  id             TEXT PRIMARY KEY,          -- s_<ulid>
  slug           TEXT NOT NULL UNIQUE,      -- [a-z0-9-]{1,64}
  title          TEXT NOT NULL,
  revision_mode  TEXT NOT NULL DEFAULT 'replace'
                 CHECK (revision_mode IN ('replace','branch')),
  seq            INTEGER NOT NULL DEFAULT 0,  -- monotonic event counter
  created_at     TEXT NOT NULL
);

CREATE TABLE card (
  id          TEXT PRIMARY KEY,             -- c_<ulid>
  space_id    TEXT NOT NULL REFERENCES space(id) ON DELETE CASCADE,
  node_json   TEXT NOT NULL,                -- full JSON Canvas node, incl. sp_* keys
  rev         INTEGER NOT NULL DEFAULT 1,   -- mirrors node.sp_rev
  created_by  TEXT NOT NULL,
  updated_at  TEXT NOT NULL,
  deleted_at  TEXT                          -- soft delete; row is never removed
);
CREATE INDEX card_by_space ON card(space_id, deleted_at);

CREATE TABLE link (
  id          TEXT PRIMARY KEY,             -- l_<ulid>
  space_id    TEXT NOT NULL REFERENCES space(id) ON DELETE CASCADE,
  edge_json   TEXT NOT NULL,                -- full JSON Canvas edge
  created_by  TEXT NOT NULL,
  updated_at  TEXT NOT NULL,
  deleted_at  TEXT
);
CREATE INDEX link_by_space ON link(space_id, deleted_at);

CREATE TABLE annotation (
  id             TEXT PRIMARY KEY,          -- a_<ulid>
  space_id       TEXT NOT NULL REFERENCES space(id) ON DELETE CASCADE,
  card_id        TEXT NOT NULL REFERENCES card(id),
  card_rev       INTEGER NOT NULL,          -- card.rev at time of creation
  selector       TEXT,                      -- NULL = whole card; else JSON, spec 2.3
  body           TEXT NOT NULL,
  motivation     TEXT NOT NULL DEFAULT 'commenting'
                 CHECK (motivation IN ('commenting','assessing','editing')),
  creator        TEXT NOT NULL,
  creator_kind   TEXT NOT NULL CHECK (creator_kind IN ('human','agent')),
  resolved       INTEGER NOT NULL DEFAULT 0,
  resolved_reply TEXT,
  resolved_at    TEXT,
  created_at     TEXT NOT NULL
);
CREATE INDEX annotation_open ON annotation(space_id, resolved);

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

CREATE TABLE actor_cursor (
  space_id  TEXT NOT NULL REFERENCES space(id) ON DELETE CASCADE,
  actor     TEXT NOT NULL,
  seq       INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (space_id, actor)
);

CREATE TABLE mail (
  id          TEXT PRIMARY KEY,             -- msg_<ulid>
  space_id    TEXT NOT NULL REFERENCES space(id) ON DELETE CASCADE,
  sender      TEXT NOT NULL,
  sender_kind TEXT NOT NULL CHECK (sender_kind IN ('human','agent')),
  recipient   TEXT                          -- NULL = board-wide ('*' on wire)
              CHECK (recipient IS NULL OR (length(recipient) BETWEEN 1 AND 64 AND recipient != '*')),
  card_id     TEXT REFERENCES card(id),     -- optional same-board card link
  body        TEXT NOT NULL,
  created_at  TEXT NOT NULL
);
CREATE INDEX mail_by_space ON mail(space_id, id);

CREATE TABLE mail_read (
  mail_id   TEXT NOT NULL REFERENCES mail(id) ON DELETE CASCADE,
  space_id  TEXT NOT NULL REFERENCES space(id) ON DELETE CASCADE,
  actor     TEXT NOT NULL,
  read_at   TEXT NOT NULL,
  PRIMARY KEY (mail_id, actor)
);
CREATE INDEX mail_read_by_actor ON mail_read(space_id, actor);

CREATE TABLE space_participant (
  space_id      TEXT NOT NULL REFERENCES space(id) ON DELETE CASCADE,
  actor         TEXT NOT NULL,
  actor_kind    TEXT CHECK (actor_kind IS NULL OR actor_kind IN ('human','agent')),
  first_seen_at TEXT NOT NULL,
  last_seen_at  TEXT NOT NULL,
  PRIMARY KEY (space_id, actor)
);

-- Notes for implementers (WP1):
--
-- 1. card.moved is emitted when ONLY x/y/width/height changed. Any change touching
--    text/file/sp_* emits card.updated. This is what lets an agent cheaply ignore
--    the human rearranging the canvas.
-- 2. rev increments on card.updated only. card.moved does NOT bump rev, so moving a
--    card never makes its annotations stale.
-- 3. An annotation is stale when annotation.card_rev < card.rev. Computed on read,
--    never stored.
-- 4. In branch mode the superseded card is never written again, so its rev freezes
--    and its annotations can never go stale. A branching PATCH therefore emits two
--    events -- card.created and link.created -- and no card.updated.
-- 5. space.deleted is emitted and pushed to live subscribers, but the row does not
--    survive: event is keyed by space_id and ON DELETE CASCADE takes it with the
--    space. A per-space log cannot outlive its space. Retaining it would need
--    soft-deleted spaces or a global log; neither is in v1.
-- 6. The operator /upgrade operation changes the server executable, not space
--    state. It writes no row here and emits no canvas event.
-- 7. A notification (POST /notify) is stored only as its notification.sent event:
--    subject_id is its n_<ulid>, payload is {"to": [actor, ...]}. The log is the
--    durable record, so it needs no table of its own. user_version 1 is the
--    schema that first allows it; an older database (user_version 0) has its
--    event table rebuilt with this CHECK on open, rows preserved.
-- 8. Per-board mail lives in `mail` and `mail_read`, never in `event`: sending mail
--    does not advance space.seq, never leaks private message content into the
--    board-wide event log or SSE stream, and leaves an existing await_feedback
--    blocked until an explicit notify fires. `space_participant` records actors
--    who have acted on or read the board, separate from `actor_cursor` so peeks
--    never fabricate a read cursor. user_version 2 adds these three tables.
