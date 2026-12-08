-- Bookmarks: names for moments, shared by everyone who can open Opscope
-- (docs/design/time-machine.md, M6). Kept until removed, and with their
-- cluster's history.
CREATE TABLE bookmarks (
	cluster   TEXT NOT NULL,
	id        TEXT NOT NULL,
	namespace TEXT NOT NULL,
	name      TEXT NOT NULL,
	at        INTEGER NOT NULL,
	created   INTEGER NOT NULL,
	PRIMARY KEY (cluster, id)
);
CREATE INDEX bookmarks_at ON bookmarks (cluster, at);
