-- Health transitions keep their object's namespace (docs/design/time-machine.md,
-- M3), so the health strip on a timeline can be read for one namespace.
-- Rows written before this get it from the object's versions; an object
-- history no longer has a version of keeps '' and only counts for "every
-- namespace".
ALTER TABLE transitions ADD COLUMN namespace TEXT NOT NULL DEFAULT '';
UPDATE transitions SET namespace = coalesce((SELECT v.namespace FROM versions v
	WHERE v.cluster = transitions.cluster AND v.uid = transitions.uid LIMIT 1), '');
CREATE INDEX transitions_ns ON transitions (cluster, namespace, at);
