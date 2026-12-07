-- The change ledger, object versions, gaps, health transitions and signal
-- occurrences (docs/design/change-log.md). Times are Unix milliseconds, UTC.
-- Postgres (v1.8) gets the same tables in its own dialect.

CREATE TABLE meta (
	key   TEXT PRIMARY KEY,
	value TEXT NOT NULL
);

CREATE TABLE clusters (
	id          TEXT PRIMARY KEY,
	fingerprint TEXT NOT NULL DEFAULT '',
	since       INTEGER NOT NULL
);

CREATE TABLE changes (
	cluster          TEXT NOT NULL,
	id               TEXT NOT NULL,
	uid              TEXT NOT NULL,
	resource         TEXT NOT NULL,
	kind             TEXT NOT NULL,
	namespace        TEXT NOT NULL,
	name             TEXT NOT NULL,
	owner_uid        TEXT NOT NULL,
	owner            TEXT,             -- JSON Ref, or NULL
	op               TEXT NOT NULL,
	version          INTEGER NOT NULL,
	resource_version TEXT NOT NULL,
	seen             INTEGER NOT NULL,
	between_from     INTEGER,
	between_to       INTEGER,
	actor_class      TEXT NOT NULL,
	actor            TEXT NOT NULL,    -- JSON Actor
	risk             TEXT NOT NULL,    -- ",image,resources," so a tag matches with LIKE
	summary          TEXT NOT NULL,
	diff             TEXT,             -- JSON []Field, or NULL
	class            TEXT NOT NULL,    -- changes or pods, for retention
	PRIMARY KEY (cluster, id)
);
CREATE INDEX changes_seen  ON changes (cluster, seen, id);
CREATE INDEX changes_uid   ON changes (cluster, uid, seen);
CREATE INDEX changes_owner ON changes (cluster, owner_uid, seen);
CREATE INDEX changes_ns    ON changes (cluster, namespace, seen);
CREATE INDEX changes_age   ON changes (class, seen);

CREATE TABLE versions (
	cluster          TEXT NOT NULL,
	uid              TEXT NOT NULL,
	version          INTEGER NOT NULL,
	resource         TEXT NOT NULL,
	kind             TEXT NOT NULL,
	namespace        TEXT NOT NULL,
	name             TEXT NOT NULL,
	resource_version TEXT NOT NULL,
	seen             INTEGER NOT NULL,
	deleted          INTEGER NOT NULL,
	pinned           INTEGER NOT NULL DEFAULT 0,
	class            TEXT NOT NULL,
	object           BLOB NOT NULL,    -- gzip-compressed JSON
	PRIMARY KEY (cluster, uid, version)
);
CREATE INDEX versions_name ON versions (cluster, resource, namespace, name);
CREATE INDEX versions_age  ON versions (class, seen);

CREATE TABLE gaps (
	cluster  TEXT NOT NULL,
	resource TEXT NOT NULL,
	from_ms  INTEGER NOT NULL,
	to_ms    INTEGER NOT NULL,
	reason   TEXT NOT NULL,
	PRIMARY KEY (cluster, resource, from_ms, reason)
);
CREATE INDEX gaps_to ON gaps (cluster, to_ms);

CREATE TABLE transitions (
	cluster    TEXT NOT NULL,
	uid        TEXT NOT NULL,
	at         INTEGER NOT NULL,
	from_state TEXT NOT NULL,
	to_state   TEXT NOT NULL,
	signals    TEXT NOT NULL,          -- JSON []string
	PRIMARY KEY (cluster, uid, at)
);
CREATE INDEX transitions_at ON transitions (cluster, at);

CREATE TABLE occurrences (
	cluster   TEXT NOT NULL,
	signal    TEXT NOT NULL,
	opened    INTEGER NOT NULL,
	uid       TEXT NOT NULL,
	resource  TEXT NOT NULL,
	kind      TEXT NOT NULL,
	namespace TEXT NOT NULL,
	name      TEXT NOT NULL,
	type      TEXT NOT NULL,
	severity  TEXT NOT NULL,
	resolved  INTEGER NOT NULL,        -- 0 while open
	count     INTEGER NOT NULL,
	evidence  TEXT,                    -- JSON, or NULL
	PRIMARY KEY (cluster, signal, opened)
);
CREATE INDEX occurrences_uid      ON occurrences (cluster, uid, opened);
CREATE INDEX occurrences_resolved ON occurrences (resolved);
