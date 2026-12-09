-- The time machine's state at a moment (docs/design/time-machine.md, M1).
--
-- versions_at lets ObjectsAt find every object of a namespace and its
-- newest version at a time from the index alone, reading an object only for
-- the version it returns.
CREATE INDEX versions_at ON versions (cluster, namespace, uid, version, seen, deleted);

-- complete is the oldest moment retention has left whole, per cluster and
-- class (changes, pods, health): what CompleteSince answers, together with
-- when the cluster's history began.
CREATE TABLE complete (
	cluster TEXT NOT NULL,
	class   TEXT NOT NULL,
	since   INTEGER NOT NULL,
	PRIMARY KEY (cluster, class)
);

-- A database from v1.7 was kept by the old rule, which deleted an object's
-- older versions by their own age, even while the version that replaced
-- them was still recent. It always deleted from the oldest, so an object
-- missing versions is one whose oldest remaining version isn't its first,
-- and its history is whole only from that version on. (What else the old
-- rule removed is older than the window, which the first retention run
-- after this records.)
INSERT INTO complete (cluster, class, since)
SELECT cluster, class, max(first_seen) FROM (
	SELECT cluster, class, min(version) AS first, min(seen) AS first_seen FROM versions GROUP BY cluster, uid
) WHERE first > 1 GROUP BY cluster, class;
