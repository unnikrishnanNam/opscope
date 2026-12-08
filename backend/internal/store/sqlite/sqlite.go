// Package sqlite is the embedded store: one SQLite file in /data, through
// the pure-Go driver modernc.org/sqlite, so the image stays a static binary
// (docs/design/change-log.md, "The store").
package sqlite

import (
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	"embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite" // registers the "sqlite" driver

	"opscope/internal/store"
)

// File is the database's name in the data folder.
const File = "opscope.db"

// Memory: SQLite keeps a page cache per connection. Two connections with a
// 4 MiB cache each keep the store inside 8 MiB of cache (contract 13).
const (
	connections = 2
	cacheKiB    = 4096
)

// Retention deletes this many rows per statement, so the writer is never
// held up for long. Deleting to get under the size cap goes in smaller steps,
// checking the size after each, so it removes no more than it must.
const (
	deleteBatch = 1000
	sizeBatch   = 100
)

//go:embed migrations/*.sql
var migrations embed.FS

// DB is the embedded store.
type DB struct {
	db   *sql.DB
	dir  string
	path string

	mu       sync.Mutex
	schema   int
	since    time.Time
	retained store.Retained
	closed   bool
}

var _ store.Store = (*DB)(nil)

// Open opens, or creates, the database in dir and brings its schema up to
// date. A database written by a newer Opscope is left untouched:
// store.ErrSchemaNewer.
func Open(ctx context.Context, dir string) (*DB, error) {
	path := filepath.Join(dir, File)
	// Read a file that's already there read-only first: opening it for
	// writing can change its header even if nothing is written, and a newer
	// Opscope's database must be left exactly as it was.
	if _, err := os.Stat(path); err == nil {
		if err := checkSchema(ctx, path); err != nil {
			return nil, err
		}
	}
	dsn := "file:" + path + "?" + strings.Join([]string{
		"_pragma=busy_timeout(5000)",
		"_pragma=auto_vacuum(INCREMENTAL)", // only takes effect on a new file, before the first table
		"_pragma=journal_mode(WAL)",
		"_pragma=synchronous(NORMAL)",
		"_pragma=cache_size(-" + strconv.Itoa(cacheKiB) + ")",
	}, "&")
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(connections)
	db.SetMaxIdleConns(connections)
	s := &DB{db: db, dir: dir, path: path}
	if err := s.migrate(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// checkSchema refuses a database whose schema is newer than this Opscope's,
// reading it read-only.
func checkSchema(ctx context.Context, path string) error {
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		return err
	}
	defer db.Close()
	ro := &DB{db: db}
	current, err := ro.schemaVersion(ctx)
	if err != nil {
		return err
	}
	if known := len(migrationNames()); current > known {
		return fmt.Errorf("%w (schema %d, this Opscope knows %d)", store.ErrSchemaNewer, current, known)
	}
	return nil
}

func migrationNames() []string {
	names, _ := fs.Glob(migrations, "migrations/*.sql")
	slices.Sort(names)
	return names
}

// migrate applies the embedded migrations the database doesn't have yet,
// each in its own transaction.
func (s *DB) migrate(ctx context.Context) error {
	names := migrationNames()
	current, err := s.schemaVersion(ctx)
	if err != nil {
		return err
	}
	if current > len(names) {
		return fmt.Errorf("%w (schema %d, this Opscope knows %d)", store.ErrSchemaNewer, current, len(names))
	}
	for i := current; i < len(names); i++ {
		body, err := migrations.ReadFile(names[i])
		if err != nil {
			return err
		}
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, string(body)); err != nil {
			tx.Rollback()
			return fmt.Errorf("migration %s: %w", filepath.Base(names[i]), err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO meta (key, value) VALUES ('schema', ?)
			ON CONFLICT (key) DO UPDATE SET value = excluded.value`, strconv.Itoa(i+1)); err != nil {
			tx.Rollback()
			return err
		}
		if i == 0 {
			if _, err := tx.ExecContext(ctx, `INSERT INTO meta (key, value) VALUES ('created', ?)`,
				strconv.FormatInt(time.Now().UnixMilli(), 10)); err != nil {
				tx.Rollback()
				return err
			}
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	s.schema = len(names)
	var created string
	if err := s.db.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = 'created'`).Scan(&created); err == nil {
		if ms, err := strconv.ParseInt(created, 10, 64); err == nil {
			s.since = fromMs(ms)
		}
	}
	return nil
}

// schemaVersion is the schema the file has: 0 for a new file.
func (s *DB) schemaVersion(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'meta'`).Scan(&n)
	if err != nil || n == 0 {
		return 0, err
	}
	var v string
	err = s.db.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = 'schema'`).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(v)
}

// Close closes the database.
func (s *DB) Close() error {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	return s.db.Close()
}

func (s *DB) check() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return store.ErrClosed
	}
	return nil
}

// --- Writing ---

// Write stores b in one transaction.
func (s *DB) Write(ctx context.Context, b store.Batch) error {
	if err := s.check(); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, c := range b.Changes {
		if err := insertChange(ctx, tx, c); err != nil {
			return fmt.Errorf("change %s: %w", c.ID, err)
		}
	}
	for _, v := range b.Versions {
		obj, err := compress(v.Object)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO versions
			(cluster, uid, version, resource, kind, namespace, name, resource_version, seen, deleted, pinned, class, object)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`,
			v.Cluster, v.Resource.UID, v.Version, v.Resource.Resource, v.Resource.Kind, v.Resource.Namespace,
			v.Resource.Name, v.ResourceVersion, ms(v.Seen), v.Deleted, v.Pinned, classOf(v.Resource.Resource), obj); err != nil {
			return fmt.Errorf("version %s/%d: %w", v.Resource.UID, v.Version, err)
		}
	}
	for _, g := range b.Gaps {
		if _, err := tx.ExecContext(ctx, `INSERT INTO gaps (cluster, resource, from_ms, to_ms, reason)
			VALUES (?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`, g.Cluster, g.Resource, ms(g.From), ms(g.To), g.Reason); err != nil {
			return err
		}
	}
	for _, t := range b.Transitions {
		signals, _ := json.Marshal(nonNil(t.Signals))
		// A second transition of an object in the same millisecond moves the
		// first one on: it keeps where the object started and takes where it
		// ended. Back where it started, there was no transition at all.
		if _, err := tx.ExecContext(ctx, `INSERT INTO transitions (cluster, uid, at, from_state, to_state, signals, namespace)
			VALUES (?, ?, ?, ?, ?, ?, ?) ON CONFLICT (cluster, uid, at) DO UPDATE SET
				to_state = excluded.to_state, signals = excluded.signals, namespace = excluded.namespace`,
			t.Cluster, t.UID, ms(t.At), t.From, t.To, string(signals), t.Namespace); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM transitions WHERE cluster = ? AND uid = ? AND at = ? AND from_state = to_state`,
			t.Cluster, t.UID, ms(t.At)); err != nil {
			return err
		}
	}
	for _, o := range b.Occurrences {
		var owner any
		if o.Owner != nil {
			b, _ := json.Marshal(o.Owner)
			owner = string(b)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO occurrences
			(cluster, signal, opened, uid, resource, kind, namespace, name, type, severity, resolved, count, evidence,
			 message, owner, last_seen, resolved_from)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (cluster, signal, opened) DO UPDATE SET
				severity = excluded.severity, resolved = excluded.resolved,
				count = excluded.count, evidence = excluded.evidence, message = excluded.message,
				owner = excluded.owner, last_seen = excluded.last_seen, resolved_from = excluded.resolved_from`,
			o.Cluster, o.Signal, ms(o.Opened), o.Resource.UID, o.Resource.Resource, o.Resource.Kind,
			o.Resource.Namespace, o.Resource.Name, o.Type, o.Severity, msOrZero(o.Resolved), o.Count, nullJSON(o.Evidence),
			o.Message, owner, msOrZero(o.LastSeen), msOrZero(o.ResolvedFrom)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func insertChange(ctx context.Context, tx *sql.Tx, c store.Change) error {
	var owner, ownerUID any = nil, ""
	if c.Owner != nil {
		b, _ := json.Marshal(c.Owner)
		owner, ownerUID = string(b), c.Owner.UID
	}
	var from, to any
	if c.Between != nil {
		from, to = ms(c.Between.From), ms(c.Between.To)
	}
	actor, _ := json.Marshal(c.Actor)
	var diff any
	if len(c.Diff) > 0 {
		b, _ := json.Marshal(c.Diff)
		diff = string(b)
	}
	risk := ""
	if len(c.Risk) > 0 {
		risk = "," + strings.Join(c.Risk, ",") + ","
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO changes
		(cluster, id, uid, resource, kind, namespace, name, owner_uid, owner, op, version, resource_version,
		 seen, between_from, between_to, actor_class, actor, risk, summary, diff, class)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`,
		c.Cluster, c.ID, c.Resource.UID, c.Resource.Resource, c.Resource.Kind, c.Resource.Namespace, c.Resource.Name,
		ownerUID, owner, c.Op, c.Version, c.ResourceVersion, ms(c.Seen), from, to, c.Actor.Class, string(actor),
		risk, c.Summary, diff, classOf(c.Resource.Resource))
	return err
}

// classOf is the retention class of a kind's rows.
func classOf(resource string) string {
	if resource == "pods" {
		return store.ClassPods
	}
	return store.ClassChanges
}

// --- Changes ---

const changeColumns = `id, cluster, uid, resource, kind, namespace, name, owner, op, version, resource_version,
	seen, between_from, between_to, actor, risk, summary`

// Changes lists changes newest first.
func (s *DB) Changes(ctx context.Context, q store.ChangeQuery) (store.Page[store.Change], error) {
	if err := s.check(); err != nil {
		return store.Page[store.Change]{}, err
	}
	where, args := changeWhere(q)
	if q.Cursor != "" {
		seen, id, err := decodeCursor(q.Cursor)
		if err != nil {
			return store.Page[store.Change]{}, err
		}
		where = append(where, "(seen < ? OR (seen = ? AND id < ?))")
		args = append(args, seen, seen, id)
	}
	limit := pageLimit(q.Limit)
	rows, err := s.db.QueryContext(ctx, `SELECT `+changeColumns+` FROM changes WHERE `+strings.Join(where, " AND ")+
		` ORDER BY seen DESC, id DESC LIMIT ?`, append(args, limit+1)...)
	if err != nil {
		return store.Page[store.Change]{}, err
	}
	defer rows.Close()
	page := store.Page[store.Change]{Items: []store.Change{}}
	for rows.Next() {
		c, err := scanChange(rows, false)
		if err != nil {
			return page, err
		}
		page.Items = append(page.Items, c)
	}
	if err := rows.Err(); err != nil {
		return page, err
	}
	if len(page.Items) > limit {
		page.Items = page.Items[:limit]
		last := page.Items[limit-1]
		page.Next = encodeCursor(ms(last.Seen), last.ID)
	}
	return page, nil
}

// changeWhere is the WHERE clause for the changes a query picks, but for
// its cursor.
func changeWhere(q store.ChangeQuery) ([]string, []any) {
	where, args := []string{"cluster = ?"}, []any{q.Cluster}
	add := func(cond string, a ...any) { where = append(where, cond); args = append(args, a...) }
	if q.UID != "" {
		add("uid = ?", q.UID)
	}
	if q.Owner != "" {
		add("owner_uid = ?", q.Owner)
	}
	if q.Namespace != "" {
		add("namespace = ?", q.Namespace)
	}
	if len(q.Resources) > 0 {
		add("resource IN ("+marks(len(q.Resources))+")", anys(q.Resources)...)
	}
	if len(q.Actors) > 0 {
		add("actor_class IN ("+marks(len(q.Actors))+")", anys(q.Actors)...)
	}
	if len(q.Ops) > 0 {
		add("op IN ("+marks(len(q.Ops))+")", anys(q.Ops)...)
	}
	if len(q.Risk) > 0 {
		var ors []string
		for _, r := range q.Risk {
			ors = append(ors, "risk LIKE ?")
			args = append(args, "%,"+likeEscape(r)+",%")
		}
		where = append(where, "("+strings.Join(ors, " OR ")+")")
	}
	if q.Text != "" {
		// LIKE ignores ASCII case. The actor is JSON: its managers and source.
		p := "%" + strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(q.Text) + "%"
		add(`(name LIKE ? ESCAPE '\' OR namespace LIKE ? ESCAPE '\' OR kind LIKE ? ESCAPE '\'
			OR summary LIKE ? ESCAPE '\' OR actor LIKE ? ESCAPE '\')`, p, p, p, p, p)
	}
	if q.NoPods {
		add("resource <> 'pods'")
	}
	if q.NoOwned {
		add("owner_uid = ''")
	}
	if !q.Since.IsZero() {
		add("seen >= ?", ms(q.Since))
	}
	if !q.Until.IsZero() {
		add("seen <= ?", ms(q.Until))
	}
	return where, args
}

// CountChanges counts changes by actor class in buckets of step from
// q.Since.
func (s *DB) CountChanges(ctx context.Context, q store.ChangeQuery, step time.Duration) ([]store.Count, error) {
	if err := s.check(); err != nil {
		return nil, err
	}
	if q.Since.IsZero() || step < time.Millisecond {
		return nil, fmt.Errorf("counting changes needs a start and a step of at least a millisecond")
	}
	where, args := changeWhere(q)
	since, size := ms(q.Since), step.Milliseconds()
	rows, err := s.db.QueryContext(ctx, `SELECT (seen - ?) / ? AS bucket, actor_class, COUNT(*) FROM changes WHERE `+
		strings.Join(where, " AND ")+` GROUP BY bucket, actor_class ORDER BY bucket, actor_class`,
		append([]any{since, size}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []store.Count{}
	for rows.Next() {
		var bucket int64
		var c store.Count
		if err := rows.Scan(&bucket, &c.Class, &c.N); err != nil {
			return nil, err
		}
		c.From = fromMs(since + bucket*size)
		out = append(out, c)
	}
	return out, rows.Err()
}

// Change returns one change with its diff.
func (s *DB) Change(ctx context.Context, cluster, id string) (store.Change, error) {
	if err := s.check(); err != nil {
		return store.Change{}, err
	}
	row := s.db.QueryRowContext(ctx, `SELECT `+changeColumns+`, diff FROM changes WHERE cluster = ? AND id = ?`, cluster, id)
	c, err := scanChange(row, true)
	if errors.Is(err, sql.ErrNoRows) {
		return c, store.ErrNotFound
	}
	return c, err
}

type scanner interface{ Scan(...any) error }

func scanChange(r scanner, withDiff bool) (store.Change, error) {
	var c store.Change
	var owner, diff sql.NullString
	var from, to sql.NullInt64
	var seen int64
	var actor, risk string
	dest := []any{&c.ID, &c.Cluster, &c.Resource.UID, &c.Resource.Resource, &c.Resource.Kind, &c.Resource.Namespace,
		&c.Resource.Name, &owner, &c.Op, &c.Version, &c.ResourceVersion, &seen, &from, &to, &actor, &risk, &c.Summary}
	if withDiff {
		dest = append(dest, &diff)
	}
	if err := r.Scan(dest...); err != nil {
		return c, err
	}
	c.Seen = fromMs(seen)
	if owner.Valid {
		c.Owner = &store.Ref{}
		if err := json.Unmarshal([]byte(owner.String), c.Owner); err != nil {
			return c, err
		}
	}
	if from.Valid && to.Valid {
		c.Between = &store.Range{From: fromMs(from.Int64), To: fromMs(to.Int64)}
	}
	if err := json.Unmarshal([]byte(actor), &c.Actor); err != nil {
		return c, err
	}
	c.Risk = []string{}
	for t := range strings.SplitSeq(strings.Trim(risk, ","), ",") {
		if t != "" {
			c.Risk = append(c.Risk, t)
		}
	}
	if diff.Valid {
		if err := json.Unmarshal([]byte(diff.String), &c.Diff); err != nil {
			return c, err
		}
	}
	return c, nil
}

// --- Versions ---

const versionColumns = `cluster, uid, version, resource, kind, namespace, name, resource_version, seen, deleted, pinned`

func scanVersion(r scanner, withObject bool) (store.Version, error) {
	var v store.Version
	var seen int64
	var obj []byte
	dest := []any{&v.Cluster, &v.Resource.UID, &v.Version, &v.Resource.Resource, &v.Resource.Kind, &v.Resource.Namespace,
		&v.Resource.Name, &v.ResourceVersion, &seen, &v.Deleted, &v.Pinned}
	if withObject {
		dest = append(dest, &obj)
	}
	if err := r.Scan(dest...); err != nil {
		return v, err
	}
	v.Seen = fromMs(seen)
	if withObject {
		raw, err := decompress(obj)
		if err != nil {
			return v, err
		}
		v.Object = raw
	}
	return v, nil
}

// Versions lists one object's versions, oldest first, without objects.
func (s *DB) Versions(ctx context.Context, cluster, uid string) ([]store.Version, error) {
	if err := s.check(); err != nil {
		return nil, err
	}
	return s.versions(ctx, false, `SELECT `+versionColumns+` FROM versions WHERE cluster = ? AND uid = ? ORDER BY version`, cluster, uid)
}

func (s *DB) versions(ctx context.Context, withObject bool, query string, args ...any) ([]store.Version, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []store.Version{}
	for rows.Next() {
		v, err := scanVersion(rows, withObject)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// Version returns one version with its object.
func (s *DB) Version(ctx context.Context, cluster, uid string, n int) (store.Version, error) {
	if err := s.check(); err != nil {
		return store.Version{}, err
	}
	return s.oneVersion(ctx, `SELECT `+versionColumns+`, object FROM versions WHERE cluster = ? AND uid = ? AND version = ?`, cluster, uid, n)
}

// VersionAt returns the newest version seen at or before at.
func (s *DB) VersionAt(ctx context.Context, cluster, uid string, at time.Time) (store.Version, error) {
	if err := s.check(); err != nil {
		return store.Version{}, err
	}
	if at.IsZero() {
		return s.oneVersion(ctx, `SELECT `+versionColumns+`, object FROM versions WHERE cluster = ? AND uid = ?
			ORDER BY version DESC LIMIT 1`, cluster, uid)
	}
	return s.oneVersion(ctx, `SELECT `+versionColumns+`, object FROM versions WHERE cluster = ? AND uid = ? AND seen <= ?
		ORDER BY version DESC LIMIT 1`, cluster, uid, ms(at))
}

func (s *DB) oneVersion(ctx context.Context, query string, args ...any) (store.Version, error) {
	v, err := scanVersion(s.db.QueryRowContext(ctx, query, args...), true)
	if errors.Is(err, sql.ErrNoRows) {
		return v, store.ErrNotFound
	}
	return v, err
}

// Named lists the objects that had this name, newest first.
func (s *DB) Named(ctx context.Context, cluster, resource, namespace, name string) ([]store.Version, error) {
	if err := s.check(); err != nil {
		return nil, err
	}
	return s.versions(ctx, false, `SELECT `+versionColumns+` FROM versions v
		WHERE cluster = ? AND resource = ? AND namespace = ? AND name = ?
		  AND version = (SELECT max(version) FROM versions w WHERE w.cluster = v.cluster AND w.uid = v.uid)
		ORDER BY seen DESC, uid`, cluster, resource, namespace, name)
}

// Latest calls fn with the newest version of every object that isn't
// deleted.
func (s *DB) Latest(ctx context.Context, cluster string, fn func(store.Version) error) error {
	if err := s.check(); err != nil {
		return err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+versionColumns+`, object FROM versions v
		WHERE cluster = ? AND deleted = 0
		  AND version = (SELECT max(version) FROM versions w WHERE w.cluster = v.cluster AND w.uid = v.uid)
		ORDER BY uid`, cluster)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		v, err := scanVersion(rows, true)
		if err != nil {
			return err
		}
		if err := fn(v); err != nil {
			return err
		}
	}
	return rows.Err()
}

// ObjectsAt calls fn with every object that existed at q.At, as its newest
// version then, in UID order.
func (s *DB) ObjectsAt(ctx context.Context, q store.ObjectsQuery, fn func(store.Version) error) error {
	if err := s.check(); err != nil {
		return err
	}
	where, args := []string{"v.cluster = ?"}, []any{q.Cluster}
	if len(q.Namespaces) > 0 {
		where = append(where, "v.namespace IN ("+marks(len(q.Namespaces))+")")
		args = append(args, anys(q.Namespaces)...)
	}
	if len(q.Resources) > 0 {
		where = append(where, "v.resource IN ("+marks(len(q.Resources))+")")
		args = append(args, anys(q.Resources)...)
	}
	// The newest version at or before At, per object; a deleted object's
	// newest version is its deletion, so it isn't called.
	newest := `(SELECT max(w.version) FROM versions w WHERE w.cluster = v.cluster AND w.uid = v.uid)`
	if !q.At.IsZero() {
		newest = `(SELECT max(w.version) FROM versions w WHERE w.cluster = v.cluster AND w.uid = v.uid AND w.seen <= ?)`
		args = append(args, ms(q.At))
	}
	where = append(where, "v.version = "+newest, "v.deleted = 0")
	object := ", v.object"
	if q.WithoutObjects {
		object = ""
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+prefixed("v.", versionColumns)+object+` FROM versions v WHERE `+
		strings.Join(where, " AND ")+` ORDER BY v.uid`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		v, err := scanVersion(rows, !q.WithoutObjects)
		if err != nil {
			return err
		}
		if err := fn(v); err != nil {
			return err
		}
	}
	return rows.Err()
}

// prefixed puts p before every column in a comma-separated list.
func prefixed(p, columns string) string {
	var out []string
	for c := range strings.SplitSeq(columns, ",") {
		out = append(out, p+strings.TrimSpace(c))
	}
	return strings.Join(out, ", ")
}

// CompleteSince is, per class, the later of when the cluster's history
// began and the oldest moment retention left whole.
func (s *DB) CompleteSince(ctx context.Context, cluster string) (map[string]time.Time, error) {
	c, err := s.Cluster(ctx, cluster)
	if err != nil {
		return nil, err
	}
	out := map[string]time.Time{store.ClassChanges: c.Since, store.ClassPods: c.Since, store.ClassHealth: c.Since}
	rows, err := s.db.QueryContext(ctx, `SELECT class, since FROM complete WHERE cluster = ?`, cluster)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var class string
		var since int64
		if err := rows.Scan(&class, &since); err != nil {
			return nil, err
		}
		if t := fromMs(since); t.After(out[class]) {
			out[class] = t
		}
	}
	return out, rows.Err()
}

// MarkComplete raises CompleteSince to at least at, for every class.
func (s *DB) MarkComplete(ctx context.Context, cluster string, at time.Time) error {
	if err := s.check(); err != nil {
		return err
	}
	for _, class := range []string{store.ClassChanges, store.ClassPods, store.ClassHealth} {
		if _, err := s.db.ExecContext(ctx, `INSERT INTO complete (cluster, class, since) VALUES (?, ?, ?)
			ON CONFLICT (cluster, class) DO UPDATE SET since = max(since, excluded.since)`, cluster, class, ms(at)); err != nil {
			return err
		}
	}
	return nil
}

// Bookmarks lists a cluster's bookmarks, oldest moment first.
func (s *DB) Bookmarks(ctx context.Context, cluster string) ([]store.Bookmark, error) {
	if err := s.check(); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT cluster, id, namespace, name, at, created FROM bookmarks
		WHERE cluster = ? ORDER BY at, id`, cluster)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []store.Bookmark{}
	for rows.Next() {
		var b store.Bookmark
		var at, created int64
		if err := rows.Scan(&b.Cluster, &b.ID, &b.Namespace, &b.Name, &at, &created); err != nil {
			return nil, err
		}
		b.At, b.Created = fromMs(at), fromMs(created)
		out = append(out, b)
	}
	return out, rows.Err()
}

// SetBookmark adds or replaces a bookmark.
func (s *DB) SetBookmark(ctx context.Context, b store.Bookmark) error {
	if err := s.check(); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO bookmarks (cluster, id, namespace, name, at, created) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (cluster, id) DO UPDATE SET namespace = excluded.namespace, name = excluded.name, at = excluded.at`,
		b.Cluster, b.ID, b.Namespace, b.Name, ms(b.At), ms(b.Created))
	return err
}

// DeleteBookmark removes a bookmark.
func (s *DB) DeleteBookmark(ctx context.Context, cluster, id string) error {
	if err := s.check(); err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx, `DELETE FROM bookmarks WHERE cluster = ? AND id = ?`, cluster, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return store.ErrNotFound
	}
	return nil
}

// Pin keeps a version through retention, or lets it go.
func (s *DB) Pin(ctx context.Context, cluster, uid string, n int, pinned bool) error {
	if err := s.check(); err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx, `UPDATE versions SET pinned = ? WHERE cluster = ? AND uid = ? AND version = ?`, pinned, cluster, uid, n)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return store.ErrNotFound
	}
	return nil
}

// --- Gaps, transitions, occurrences ---

// Gaps lists the gaps that overlap [from, to], oldest first.
func (s *DB) Gaps(ctx context.Context, cluster string, from, to time.Time) ([]store.Gap, error) {
	if err := s.check(); err != nil {
		return nil, err
	}
	where, args := "cluster = ?", []any{cluster}
	if !from.IsZero() {
		where += " AND to_ms >= ?"
		args = append(args, ms(from))
	}
	if !to.IsZero() {
		where += " AND from_ms <= ?"
		args = append(args, ms(to))
	}
	rows, err := s.db.QueryContext(ctx, `SELECT cluster, resource, from_ms, to_ms, reason FROM gaps WHERE `+where+
		` ORDER BY from_ms, resource, reason`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []store.Gap{}
	for rows.Next() {
		var g store.Gap
		var f, t int64
		if err := rows.Scan(&g.Cluster, &g.Resource, &f, &t, &g.Reason); err != nil {
			return nil, err
		}
		g.From, g.To = fromMs(f), fromMs(t)
		out = append(out, g)
	}
	return out, rows.Err()
}

// Transitions lists health transitions, oldest first.
func (s *DB) Transitions(ctx context.Context, q store.TransitionQuery) ([]store.Transition, error) {
	if err := s.check(); err != nil {
		return nil, err
	}
	where, args := "cluster = ?", []any{q.Cluster}
	if q.UID != "" {
		where += " AND uid = ?"
		args = append(args, q.UID)
	}
	if q.Namespace != "" {
		where += " AND namespace = ?"
		args = append(args, q.Namespace)
	}
	if !q.Since.IsZero() {
		where += " AND at >= ?"
		args = append(args, ms(q.Since))
	}
	if !q.Until.IsZero() {
		where += " AND at <= ?"
		args = append(args, ms(q.Until))
	}
	rows, err := s.db.QueryContext(ctx, `SELECT cluster, uid, at, from_state, to_state, signals, namespace FROM transitions WHERE `+
		where+` ORDER BY at, uid LIMIT ?`, append(args, plainLimit(q.Limit))...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []store.Transition{}
	for rows.Next() {
		var t store.Transition
		var at int64
		var signals string
		if err := rows.Scan(&t.Cluster, &t.UID, &at, &t.From, &t.To, &signals, &t.Namespace); err != nil {
			return nil, err
		}
		t.At = fromMs(at)
		if err := json.Unmarshal([]byte(signals), &t.Signals); err != nil {
			return nil, err
		}
		if len(t.Signals) == 0 {
			t.Signals = nil
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// Occurrences lists signal occurrences, newest opened first.
func (s *DB) Occurrences(ctx context.Context, q store.OccurrenceQuery) ([]store.Occurrence, error) {
	if err := s.check(); err != nil {
		return nil, err
	}
	where, args := "cluster = ?", []any{q.Cluster}
	if q.UID != "" {
		where += " AND uid = ?"
		args = append(args, q.UID)
	}
	if q.Signal != "" {
		where += " AND signal = ?"
		args = append(args, q.Signal)
	}
	if q.Open {
		where += " AND resolved = 0"
	}
	if !q.Since.IsZero() {
		where += " AND (resolved = 0 OR resolved >= ?)"
		args = append(args, ms(q.Since))
	}
	if !q.OpenAt.IsZero() {
		where += " AND opened <= ? AND (resolved = 0 OR resolved > ?)"
		args = append(args, ms(q.OpenAt), ms(q.OpenAt))
	}
	rows, err := s.db.QueryContext(ctx, `SELECT cluster, signal, opened, uid, resource, kind, namespace, name, type,
		severity, resolved, count, evidence, message, owner, last_seen, resolved_from FROM occurrences WHERE `+where+
		` ORDER BY opened DESC, signal LIMIT ?`,
		append(args, plainLimit(q.Limit))...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []store.Occurrence{}
	for rows.Next() {
		var o store.Occurrence
		var opened, resolved, lastSeen, resolvedFrom int64
		var evidence, owner sql.NullString
		if err := rows.Scan(&o.Cluster, &o.Signal, &opened, &o.Resource.UID, &o.Resource.Resource, &o.Resource.Kind,
			&o.Resource.Namespace, &o.Resource.Name, &o.Type, &o.Severity, &resolved, &o.Count, &evidence,
			&o.Message, &owner, &lastSeen, &resolvedFrom); err != nil {
			return nil, err
		}
		o.Opened = fromMs(opened)
		if resolved != 0 {
			o.Resolved = fromMs(resolved)
		}
		if lastSeen != 0 {
			o.LastSeen = fromMs(lastSeen)
		}
		if resolvedFrom != 0 {
			o.ResolvedFrom = fromMs(resolvedFrom)
		}
		if owner.Valid {
			var ref store.Ref
			if json.Unmarshal([]byte(owner.String), &ref) == nil {
				o.Owner = &ref
			}
		}
		if evidence.Valid {
			o.Evidence = json.RawMessage(evidence.String)
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// --- Clusters and the heartbeat ---

// Cluster returns what the store knows about a cluster.
func (s *DB) Cluster(ctx context.Context, id string) (store.Cluster, error) {
	if err := s.check(); err != nil {
		return store.Cluster{}, err
	}
	var c store.Cluster
	var since int64
	err := s.db.QueryRowContext(ctx, `SELECT id, fingerprint, since FROM clusters WHERE id = ?`, id).Scan(&c.ID, &c.Fingerprint, &since)
	if errors.Is(err, sql.ErrNoRows) {
		return c, store.ErrNotFound
	}
	c.Since = fromMs(since)
	return c, err
}

// SetCluster records a cluster.
func (s *DB) SetCluster(ctx context.Context, c store.Cluster) error {
	if err := s.check(); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO clusters (id, fingerprint, since) VALUES (?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET fingerprint = excluded.fingerprint, since = excluded.since`, c.ID, c.Fingerprint, ms(c.Since))
	return err
}

// DeleteCluster removes a cluster's whole history, in one transaction.
func (s *DB) DeleteCluster(ctx context.Context, id string) error {
	if err := s.check(); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, table := range []string{"changes", "versions", "gaps", "transitions", "occurrences", "complete", "bookmarks", "clusters"} {
		col := "cluster"
		if table == "clusters" {
			col = "id"
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM `+table+` WHERE `+col+` = ?`, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Heartbeat records now and returns the previous heartbeat.
func (s *DB) Heartbeat(ctx context.Context, now time.Time) (time.Time, error) {
	if err := s.check(); err != nil {
		return time.Time{}, err
	}
	var prev string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = 'heartbeat'`).Scan(&prev)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, err
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO meta (key, value) VALUES ('heartbeat', ?)
		ON CONFLICT (key) DO UPDATE SET value = excluded.value`, strconv.FormatInt(ms(now), 10)); err != nil {
		return time.Time{}, err
	}
	if prev == "" {
		return time.Time{}, nil
	}
	n, err := strconv.ParseInt(prev, 10, 64)
	if err != nil {
		return time.Time{}, err
	}
	return fromMs(n), nil
}

// --- Retention ---

// Retain deletes what p no longer keeps: by age first, then the oldest rows
// while the database is over its cap.
//
// By age, every moment of the window stays whole (store.Policy): a version
// goes once the version that replaced it is older than the window, and a
// health transition once the one after it is. An object's newest version is
// kept while the object exists, and pinned versions are kept however old.
// Each run records the oldest moment it left whole, per cluster and class
// (CompleteSince).
func (s *DB) Retain(ctx context.Context, p store.Policy, now time.Time) (store.Retained, error) {
	var r store.Retained
	if err := s.check(); err != nil {
		return r, err
	}
	// ?1 is the window's start for the entry's class.
	byAge := []struct {
		table, where string
		age          time.Duration
	}{
		{"changes", "class = 'changes' AND seen < ?1", p.Changes},
		{"changes", "class = 'pods' AND seen < ?1", p.Pods},
		{"versions", "class = 'changes' AND " + replacedBefore, p.Changes},
		{"versions", "class = 'pods' AND " + replacedBefore, p.Pods},
		// Only once a deleted object's older versions are gone (above), so
		// an older version never becomes its newest and brings it back.
		{"versions", "class = 'changes' AND seen < ?1 AND " + deletedObject, p.Changes},
		{"versions", "class = 'pods' AND seen < ?1 AND " + deletedObject, p.Pods},
		{"gaps", "to_ms < ?1", p.Health},
		{"transitions", transitionReplacedBefore, p.Health},
		{"occurrences", "resolved <> 0 AND resolved < ?1", p.Health},
	}
	for _, d := range byAge {
		if d.age <= 0 {
			continue
		}
		n, err := s.deleteWhere(ctx, d.table, d.where, ms(now.Add(-d.age)))
		r.ByAge += n
		if err != nil {
			return r, err
		}
	}
	for class, age := range map[string]time.Duration{store.ClassChanges: p.Changes, store.ClassPods: p.Pods, store.ClassHealth: p.Health} {
		if age <= 0 {
			continue
		}
		if _, err := s.db.ExecContext(ctx, `INSERT INTO complete (cluster, class, since) SELECT id, ?, ? FROM clusters
			WHERE true ON CONFLICT (cluster, class) DO UPDATE SET since = max(since, excluded.since)`,
			class, ms(now.Add(-age))); err != nil {
			return r, err
		}
	}

	limit := s.cap(p)
	for limit > 0 {
		used, err := s.used(ctx)
		if err != nil {
			return r, err
		}
		if used <= limit {
			break
		}
		// The oldest of everything retention may remove, a batch at a time.
		n, err := s.deleteOldest(ctx)
		r.BySize += n
		if err != nil {
			return r, err
		}
		if n == 0 {
			break // nothing left that may go
		}
	}
	if _, err := s.db.ExecContext(ctx, `PRAGMA incremental_vacuum`); err != nil {
		return r, err
	}
	s.mu.Lock()
	s.retained = store.Retained{BySize: r.BySize}
	s.mu.Unlock()
	return r, nil
}

// Which rows retention may remove, as conditions on their table. ?1, where
// there is one, is the window's start.
const (
	// A version replaced before ?1: it wasn't current at any moment since.
	// The newest version of an object has nothing after it, so it stays
	// while the object exists.
	replacedBefore = `pinned = 0 AND EXISTS (SELECT 1 FROM versions w
		WHERE w.cluster = versions.cluster AND w.uid = versions.uid AND w.version > versions.version AND w.seen < ?1)`
	// A deleted object's last version goes only after its older ones, so
	// none of them is ever left as its newest.
	deletedObject = `pinned = 0 AND deleted = 1 AND NOT EXISTS (SELECT 1 FROM versions w
		WHERE w.cluster = versions.cluster AND w.uid = versions.uid AND w.version < versions.version)`
	// A transition replaced before ?1, or older than ?1 and about an
	// object history no longer has a version of. An object's newest
	// transition is its health now, and stays while the object is known.
	transitionReplacedBefore = `(EXISTS (SELECT 1 FROM transitions n
		WHERE n.cluster = transitions.cluster AND n.uid = transitions.uid AND n.at > transitions.at AND n.at < ?1)
		OR (at < ?1 AND NOT EXISTS (SELECT 1 FROM versions v WHERE v.cluster = transitions.cluster AND v.uid = transitions.uid)))`
)

func (s *DB) deleteWhere(ctx context.Context, table, where string, args ...any) (int64, error) {
	var total int64
	for {
		res, err := s.db.ExecContext(ctx, `DELETE FROM `+table+` WHERE rowid IN (SELECT rowid FROM `+table+
			` WHERE `+where+` LIMIT `+strconv.Itoa(deleteBatch)+`)`, args...)
		if err != nil {
			return total, err
		}
		n, _ := res.RowsAffected()
		total += n
		if n < deleteBatch {
			return total, nil
		}
	}
}

// What retention by size may remove, oldest first. Each query gives a row's
// rowid, cluster and class, and the moment from which history is whole
// without it: for a version or transition, when the one after it came.
type sizeRule struct{ table, query string }

var bySize = struct{ first, then []sizeRule }{
	first: []sizeRule{
		{"changes", `SELECT rowid, cluster, '', 0 FROM changes ORDER BY seen`},
		{"versions", `SELECT rowid, cluster, class, replaced FROM (SELECT rowid, cluster, class,
			(SELECT min(w.seen) FROM versions w WHERE w.cluster = v.cluster AND w.uid = v.uid AND w.version > v.version) AS replaced
			FROM versions v WHERE pinned = 0) WHERE replaced IS NOT NULL ORDER BY replaced`},
		{"versions", `SELECT rowid, cluster, class, seen FROM versions WHERE ` + deletedObject + ` ORDER BY seen`},
	},
	then: []sizeRule{
		{"transitions", `SELECT rowid, cluster, 'health', replaced FROM (SELECT rowid, cluster,
			coalesce((SELECT min(n.at) FROM transitions n WHERE n.cluster = t.cluster AND n.uid = t.uid AND n.at > t.at),
				CASE WHEN NOT EXISTS (SELECT 1 FROM versions v WHERE v.cluster = t.cluster AND v.uid = t.uid) THEN t.at END) AS replaced
			FROM transitions t) WHERE replaced IS NOT NULL ORDER BY replaced`},
		{"occurrences", `SELECT rowid, cluster, 'health', resolved FROM occurrences WHERE resolved <> 0 ORDER BY resolved`},
		{"gaps", `SELECT rowid, cluster, 'health', to_ms FROM gaps ORDER BY to_ms`},
	},
}

// deleteOldest deletes a batch of the oldest rows retention may remove:
// changes and versions first, then health history. It moves each cluster's
// CompleteSince past what it removed.
func (s *DB) deleteOldest(ctx context.Context) (int64, error) {
	var total int64
	for _, set := range [][]sizeRule{bySize.first, bySize.then} {
		for _, d := range set {
			n, err := s.deleteTracked(ctx, d.table, d.query)
			total += n
			if err != nil {
				return total, err
			}
		}
		if total > 0 {
			return total, nil
		}
	}
	return total, nil
}

// deleteTracked deletes the first sizeBatch rows query picks and records,
// per cluster and class, the latest moment the deleted rows leave whole.
func (s *DB) deleteTracked(ctx context.Context, table, query string) (int64, error) {
	rows, err := s.db.QueryContext(ctx, query+` LIMIT `+strconv.Itoa(sizeBatch))
	if err != nil {
		return 0, err
	}
	var rowids []any
	whole := map[[2]string]int64{}
	for rows.Next() {
		var rowid, t int64
		var cluster, class string
		if err := rows.Scan(&rowid, &cluster, &class, &t); err != nil {
			rows.Close()
			return 0, err
		}
		rowids = append(rowids, rowid)
		if k := [2]string{cluster, class}; class != "" && t > whole[k] {
			whole[k] = t
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil || len(rowids) == 0 {
		return 0, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `DELETE FROM `+table+` WHERE rowid IN (`+marks(len(rowids))+`)`, rowids...)
	if err != nil {
		return 0, err
	}
	for k, t := range whole {
		if _, err := tx.ExecContext(ctx, `INSERT INTO complete (cluster, class, since) VALUES (?, ?, ?)
			ON CONFLICT (cluster, class) DO UPDATE SET since = max(since, excluded.since)`, k[0], k[1], t); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// cap is the size the database may use under p, in bytes; 0 for no cap.
func (s *DB) cap(p store.Policy) int64 {
	limit := p.MaxBytes
	if p.MaxShare > 0 {
		if fsSize := store.FilesystemSize(s.dir); fsSize > 0 {
			share := int64(float64(fsSize) * p.MaxShare)
			if limit == 0 || share < limit {
				limit = share
			}
		}
	}
	return limit
}

// used is the space the database's rows take: its pages less the free ones.
func (s *DB) used(ctx context.Context) (int64, error) {
	var pages, free, size int64
	if err := s.db.QueryRowContext(ctx, `PRAGMA page_count`).Scan(&pages); err != nil {
		return 0, err
	}
	if err := s.db.QueryRowContext(ctx, `PRAGMA freelist_count`).Scan(&free); err != nil {
		return 0, err
	}
	if err := s.db.QueryRowContext(ctx, `PRAGMA page_size`).Scan(&size); err != nil {
		return 0, err
	}
	return (pages - free) * size, nil
}

// Status describes the store.
func (s *DB) Status(ctx context.Context) store.Status {
	st := store.Status{Backend: "embedded", State: store.StateOK, Path: s.path,
		Filesystem: store.FilesystemSize(s.dir), Persistence: store.Persistence(s.dir)}
	s.mu.Lock()
	st.Schema, st.Since, st.Retained = s.schema, s.since, s.retained
	closed := s.closed
	s.mu.Unlock()
	if closed {
		st.State, st.Reason = store.StateUnavailable, "closed"
		return st
	}
	var pages, size int64
	if s.db.QueryRowContext(ctx, `PRAGMA page_count`).Scan(&pages) == nil &&
		s.db.QueryRowContext(ctx, `PRAGMA page_size`).Scan(&size) == nil {
		st.Size = pages * size
	}
	return st
}

// --- Helpers ---

func ms(t time.Time) int64 { return t.UnixMilli() }

func msOrZero(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

func fromMs(n int64) time.Time { return time.UnixMilli(n).UTC() }

func marks(n int) string { return strings.TrimSuffix(strings.Repeat("?, ", n), ", ") }

func anys(s []string) []any {
	out := make([]any, len(s))
	for i, v := range s {
		out[i] = v
	}
	return out
}

// likeEscape keeps a tag from matching as a pattern. Tags are plain words,
// so this only guards against a stray % or _ in a query.
func likeEscape(s string) string {
	return strings.NewReplacer("%", "", "_", "").Replace(s)
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func nullJSON(b json.RawMessage) any {
	if len(b) == 0 {
		return nil
	}
	return string(b)
}

func pageLimit(n int) int {
	switch {
	case n <= 0:
		return store.DefaultLimit
	case n > store.MaxLimit:
		return store.MaxLimit
	}
	return n
}

// plainLimit is the limit for lists without paging: up to 100,000 rows.
func plainLimit(n int) int {
	if n <= 0 || n > 100_000 {
		return 100_000
	}
	return n
}

func encodeCursor(seen int64, id string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(seen, 10) + ":" + id))
}

func decodeCursor(c string) (int64, string, error) {
	b, err := base64.RawURLEncoding.DecodeString(c)
	if err != nil {
		return 0, "", store.ErrBadCursor
	}
	seen, id, ok := strings.Cut(string(b), ":")
	n, err := strconv.ParseInt(seen, 10, 64)
	if !ok || err != nil {
		return 0, "", store.ErrBadCursor
	}
	return n, id, nil
}

// Compressors are reused: a new gzip writer allocates about 800 KB of
// state, which for every version written made the store churn through
// gigabytes and hold on to hundreds of megabytes (phase notes, C1).
var (
	gzipWriters = sync.Pool{New: func() any { return gzip.NewWriter(io.Discard) }}
	gzipReaders sync.Pool // *gzip.Reader; made by the first decompress
)

func compress(b []byte) ([]byte, error) {
	var buf bytes.Buffer
	w := gzipWriters.Get().(*gzip.Writer)
	defer gzipWriters.Put(w)
	w.Reset(&buf)
	if _, err := w.Write(b); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func decompress(b []byte) (json.RawMessage, error) {
	var r *gzip.Reader
	if pooled, ok := gzipReaders.Get().(*gzip.Reader); ok {
		r = pooled
		if err := r.Reset(bytes.NewReader(b)); err != nil {
			return nil, err
		}
	} else {
		var err error
		if r, err = gzip.NewReader(bytes.NewReader(b)); err != nil {
			return nil, err
		}
	}
	defer gzipReaders.Put(r)
	out, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	return out, r.Close()
}
