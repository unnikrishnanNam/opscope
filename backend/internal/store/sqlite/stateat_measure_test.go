package sqlite

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"

	"opscope/internal/store"
)

// TestStateAtCost measures what the time machine's rebuild costs
// (docs/design/time-machine.md, M1): ObjectsAt over a generated history,
// decoding the versions into typed objects, and the memory those objects
// take, for a namespace and for the whole cluster.
//
//	OPSCOPE_STATE_AT_OBJECTS=10000 go test ./internal/store/sqlite -run StateAtCost -v
//
// The history has that many objects spread over namespaces of 1,000, two
// pods to each Deployment, each changed a few times over 14 days, with a
// fifth of them deleted along the way. It's skipped unless
// OPSCOPE_STATE_AT_OBJECTS is set. The numbers are in the record's phase
// notes, M1.
func TestStateAtCost(t *testing.T) {
	objects, _ := strconv.Atoi(os.Getenv("OPSCOPE_STATE_AT_OBJECTS"))
	if objects <= 0 {
		t.Skip("set OPSCOPE_STATE_AT_OBJECTS to measure")
	}
	ctx := context.Background()
	db, err := Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	day := 24 * time.Hour
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	end := t0.Add(14 * day)
	deployment, pod := deploymentJSON(), podJSON()
	x := uint32(11)
	rnd := func(n int) int {
		x ^= x << 13
		x ^= x >> 17
		x ^= x << 5
		return int(x % uint32(n))
	}
	var b store.Batch
	rows := 0
	flush := func(force bool) {
		if len(b.Versions) >= 500 || (force && len(b.Versions) > 0) {
			if err := db.Write(ctx, b); err != nil {
				t.Fatal(err)
			}
			rows += len(b.Versions)
			b = store.Batch{}
		}
	}
	start := time.Now()
	namespaces := max(1, objects/1000)
	for i := range objects {
		ns := fmt.Sprintf("ns-%02d", i%namespaces)
		resource, kind, obj := "pods", "Pod", pod
		if i%3 == 0 {
			resource, kind, obj = "deployments", "Deployment", deployment
		}
		uid := fmt.Sprintf("uid-%06d", i)
		ref := store.Ref{UID: uid, Resource: resource, Kind: kind, Namespace: ns, Name: fmt.Sprintf("web-%06d", i)}
		seen := t0.Add(time.Duration(rnd(48)) * time.Hour)
		for n := 1; seen.Before(end); n++ {
			v := store.Version{Cluster: "c1", Resource: ref, Version: n, ResourceVersion: strconv.Itoa(rows), Seen: seen,
				Object: json.RawMessage(fmt.Sprintf(obj, i*10+n))}
			v.Deleted = n > 1 && rnd(10) == 0
			b.Versions = append(b.Versions, v)
			flush(false)
			if v.Deleted {
				break
			}
			seen = seen.Add(time.Duration(12+rnd(5*24)) * time.Hour)
		}
	}
	flush(true)
	size := db.Status(ctx).Size
	t.Logf("history: %d objects in %d namespaces, %d versions, %.1f MiB, written in %v", objects, namespaces, rows,
		float64(size)/(1<<20), time.Since(start).Round(time.Millisecond))

	mid := t0.Add(10 * day)
	plan := func(label, query string, args ...any) {
		r, err := db.db.QueryContext(ctx, `EXPLAIN QUERY PLAN `+query, args...)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close()
		var lines []string
		for r.Next() {
			var id, parent, unused int
			var detail string
			r.Scan(&id, &parent, &unused, &detail)
			lines = append(lines, detail)
		}
		t.Logf("plan, %s: %s", label, strings.Join(lines, " | "))
	}
	plan("ObjectsAt, one namespace", `SELECT `+prefixed("v.", versionColumns)+`, v.object FROM versions v
		WHERE v.cluster = ? AND v.namespace IN (?) AND v.version = (SELECT max(w.version) FROM versions w
		WHERE w.cluster = v.cluster AND w.uid = v.uid AND w.seen <= ?) AND v.deleted = 0 ORDER BY v.uid`, "c1", "ns-00", ms(mid))

	// timed runs fn five times and reports the median.
	timed := func(fn func() int) (time.Duration, int) {
		var ds []time.Duration
		n := 0
		for range 5 {
			s := time.Now()
			n = fn()
			ds = append(ds, time.Since(s))
		}
		slices.Sort(ds)
		return ds[2], n
	}
	for _, q := range []struct {
		label string
		q     store.ObjectsQuery
	}{
		{"one namespace", store.ObjectsQuery{Cluster: "c1", Namespaces: []string{"ns-00"}, At: mid}},
		{"one namespace, now", store.ObjectsQuery{Cluster: "c1", Namespaces: []string{"ns-00"}}},
		{"whole cluster", store.ObjectsQuery{Cluster: "c1", At: mid}},
	} {
		var raw []store.Version
		d, n := timed(func() int {
			raw = raw[:0]
			if err := db.ObjectsAt(ctx, q.q, func(v store.Version) error { raw = append(raw, v); return nil }); err != nil {
				t.Fatal(err)
			}
			return len(raw)
		})
		// The same rows without decompressing: what the query itself costs.
		bare, _ := timed(func() int {
			args := []any{"c1"}
			where := ""
			if len(q.q.Namespaces) > 0 {
				where, args = " AND v.namespace = ?", append(args, q.q.Namespaces[0])
			}
			seen := ""
			if !q.q.At.IsZero() {
				seen, args = " AND w.seen <= ?", append(args, ms(q.q.At))
			}
			r, err := db.db.QueryContext(ctx, `SELECT v.uid, v.version FROM versions v WHERE v.cluster = ?`+where+
				` AND v.version = (SELECT max(w.version) FROM versions w WHERE w.cluster = v.cluster AND w.uid = v.uid`+seen+
				`) AND v.deleted = 0 ORDER BY v.uid`, args...)
			if err != nil {
				t.Fatal(err)
			}
			c := 0
			for r.Next() {
				c++
			}
			r.Close()
			return c
		})

		runtime.GC()
		var before runtime.MemStats
		runtime.ReadMemStats(&before)
		var typed []any
		decode, _ := timed(func() int {
			typed = typed[:0]
			for _, v := range raw {
				var obj any
				switch v.Resource.Resource {
				case "pods":
					obj = &corev1.Pod{}
				default:
					obj = &appsv1.Deployment{}
				}
				if err := json.Unmarshal(v.Object, obj); err != nil {
					t.Fatal(err)
				}
				typed = append(typed, obj)
			}
			return len(typed)
		})
		runtime.GC()
		var after runtime.MemStats
		runtime.ReadMemStats(&after)
		held := int64(after.HeapAlloc) - int64(before.HeapAlloc)
		t.Logf("%-20s %5d objects: query %6v (rows only %6v), decode %6v, total %6v; typed objects hold %.1f MiB",
			q.label, n, d.Round(time.Millisecond), bare.Round(time.Millisecond), decode.Round(time.Millisecond),
			(d + decode).Round(time.Millisecond), float64(held)/(1<<20))
		runtime.KeepAlive(typed)
		runtime.KeepAlive(raw)
	}
	t.Logf("peak RSS %.1f MiB", float64(maxRSS())/(1<<20))

	// What the new retention rule keeps that the old one deleted: run at the
	// end of the history with the default windows for the two classes.
	old := `seen < ?1 AND pinned = 0 AND version < (SELECT max(version) FROM versions w
		WHERE w.cluster = versions.cluster AND w.uid = versions.uid)`
	for _, c := range []struct {
		class  string
		window time.Duration
	}{{store.ClassChanges, store.DefaultPolicy.Changes / 2}, {store.ClassPods, store.DefaultPolicy.Pods}} {
		cutoff := ms(end.Add(-c.window))
		count := func(rule string) (n, bytes int64) {
			db.db.QueryRowContext(ctx, `SELECT count(*), coalesce(sum(length(object)), 0) FROM versions
				WHERE class = ?2 AND `+rule, cutoff, c.class).Scan(&n, &bytes)
			return n, bytes
		}
		oldN, oldB := count(old)
		newN, newB := count(replacedBefore)
		var total, totalB int64
		db.db.QueryRowContext(ctx, `SELECT count(*), sum(length(object)) FROM versions WHERE class = ?`, c.class).Scan(&total, &totalB)
		t.Logf("retention, %s with a %v window: the old rule deletes %d versions (%.1f MiB), the new one %d (%.1f MiB): "+
			"%d more kept (%.2f MiB, %.1f%% of the class's %.1f MiB)", c.class, c.window, oldN, float64(oldB)/(1<<20),
			newN, float64(newB)/(1<<20), oldN-newN, float64(oldB-newB)/(1<<20), 100*float64(oldB-newB)/float64(totalB),
			float64(totalB)/(1<<20))
	}
}

// podJSON is a pod as the ledger keeps it (no status), owned by a
// ReplicaSet, with %d in its image tag so objects differ.
func podJSON() string {
	return `{"metadata":{"name":"web-7d9f-x1","namespace":"shop","uid":"p","labels":{"app.kubernetes.io/name":"web",` +
		`"pod-template-hash":"7d9f"},"ownerReferences":[{"apiVersion":"apps/v1","kind":"ReplicaSet","name":"web-7d9f",` +
		`"uid":"rs","controller":true,"blockOwnerDeletion":true}],"creationTimestamp":"2026-12-01T00:00:00Z"},` +
		`"spec":{"serviceAccountName":"web","nodeName":"worker-1","containers":[{"name":"web",` +
		`"image":"registry.example.com/shop/web:1.%d","ports":[{"name":"http","containerPort":8080,"protocol":"TCP"}],` +
		`"env":[{"name":"LOG_LEVEL","value":"info"},{"name":"DB_HOST","valueFrom":{"configMapKeyRef":{"name":"web-config",` +
		`"key":"db_host"}}},{"name":"DB_PASSWORD","valueFrom":{"secretKeyRef":{"name":"web-db","key":"password"}}}],` +
		`"resources":{"requests":{"cpu":"100m","memory":"128Mi"},"limits":{"memory":"256Mi"}},"readinessProbe":` +
		`{"httpGet":{"path":"/ready","port":"http","scheme":"HTTP"},"periodSeconds":5,"timeoutSeconds":1,"successThreshold":1,` +
		`"failureThreshold":3},"volumeMounts":[{"name":"config","mountPath":"/etc/web"},{"name":"kube-api-access-x1",` +
		`"readOnly":true,"mountPath":"/var/run/secrets/kubernetes.io/serviceaccount"}],"terminationMessagePath":` +
		`"/dev/termination-log","terminationMessagePolicy":"File","imagePullPolicy":"IfNotPresent"}],` +
		`"volumes":[{"name":"config","configMap":{"name":"web-config","defaultMode":420}},{"name":"kube-api-access-x1",` +
		`"projected":{"sources":[{"serviceAccountToken":{"expirationSeconds":3607,"path":"token"}},{"configMap":` +
		`{"name":"kube-root-ca.crt","items":[{"key":"ca.crt","path":"ca.crt"}]}}],"defaultMode":420}}],` +
		`"restartPolicy":"Always","terminationGracePeriodSeconds":30,"dnsPolicy":"ClusterFirst","schedulerName":` +
		`"default-scheduler","tolerations":[{"key":"node.kubernetes.io/not-ready","operator":"Exists","effect":"NoExecute",` +
		`"tolerationSeconds":300}],"priority":0,"enableServiceLinks":true,"preemptionPolicy":"PreemptLowerPriority"}}`
}
