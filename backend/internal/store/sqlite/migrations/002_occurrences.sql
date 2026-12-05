-- What the Issues page's Resolved tab shows of a signal once it's only in
-- history (phase C4): its message, the workload it's grouped under, when
-- it was last found, and, for one that went away while Opscope was
-- stopped, the earliest it can have resolved.
ALTER TABLE occurrences ADD COLUMN message TEXT NOT NULL DEFAULT '';
ALTER TABLE occurrences ADD COLUMN owner TEXT;                       -- JSON Ref, or NULL
ALTER TABLE occurrences ADD COLUMN last_seen INTEGER NOT NULL DEFAULT 0;
ALTER TABLE occurrences ADD COLUMN resolved_from INTEGER NOT NULL DEFAULT 0;
