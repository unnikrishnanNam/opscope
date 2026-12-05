package sqlite

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"opscope/internal/store"
)

// TestStoreMemory reports what the embedded store costs in memory: the
// process's peak resident size, which includes SQLite's page cache (the
// driver keeps it outside Go's heap), after opening an empty database, after
// filling it, and after the queries the pages make.
//
//	OPSCOPE_STORE_MEMORY_MB=100 go test ./internal/store/sqlite -run StoreMemory -v
//
// It's skipped unless OPSCOPE_STORE_MEMORY_MB is set. The numbers are in
// docs/design/change-log.md, phase notes C1.
func TestStoreMemory(t *testing.T) {
	mb, _ := strconv.Atoi(os.Getenv("OPSCOPE_STORE_MEMORY_MB"))
	if mb <= 0 {
		t.Skip("set OPSCOPE_STORE_MEMORY_MB to measure")
	}
	ctx := context.Background()
	report := func(stage string) {
		runtime.GC()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		t.Logf("%-28s heap %6.1f MiB, sys %6.1f MiB, RSS now %6.1f MiB, peak RSS %6.1f MiB", stage,
			float64(m.HeapAlloc)/(1<<20), float64(m.Sys)/(1<<20), float64(rssNow())/(1<<20), float64(maxRSS())/(1<<20))
	}
	report("before opening")
	dir := t.TempDir()
	db, err := Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	report("empty database open")
	var cacheSize int
	db.db.QueryRowContext(ctx, `PRAGMA cache_size`).Scan(&cacheSize)
	var mmap int
	db.db.QueryRowContext(ctx, `PRAGMA mmap_size`).Scan(&mmap)
	t.Logf("cache_size %d, mmap_size %d", cacheSize, mmap)

	// Deployment-sized objects (about 3 KiB of JSON, 1 KiB compressed) and
	// changes with a small diff, written in the writer's batch size.
	obj := deploymentJSON()
	start := time.Now()
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	var b store.Batch
	i := 0
	for db.Status(ctx).Size < int64(mb)<<20 {
		for range 500 {
			uid := fmt.Sprintf("uid-%05d", i%5000)
			n := i/5000 + 1
			seen := t0.Add(time.Duration(i) * time.Second)
			ref := store.Ref{UID: uid, Resource: "deployments", Kind: "Deployment", Namespace: fmt.Sprintf("ns-%02d", i%40), Name: "web-" + uid}
			b.Versions = append(b.Versions, store.Version{Cluster: "c1", Resource: ref, Version: n, ResourceVersion: strconv.Itoa(i), Seen: seen,
				Object: json.RawMessage(fmt.Sprintf(obj, i))})
			b.Changes = append(b.Changes, store.Change{ID: fmt.Sprintf("ch-%08d", i), Cluster: "c1", Resource: ref, Op: store.OpUpdated,
				Version: n, ResourceVersion: strconv.Itoa(i), Seen: seen, Actor: store.Actor{Class: "automation", Managers: []string{"helm"}},
				Risk: []string{"image"}, Summary: "image web:1 → web:2",
				Diff: []store.Field{{Path: "spec.template.spec.containers[web].image", Op: "change",
					Old: json.RawMessage(`"web:1"`), New: json.RawMessage(`"web:2"`)}}})
			i++
		}
		if err := db.Write(ctx, b); err != nil {
			t.Fatal(err)
		}
		b = store.Batch{}
	}
	elapsed := time.Since(start)
	t.Logf("wrote %d changes and versions (%d MiB) in %v: %.0f rows a second", i, db.Status(ctx).Size>>20,
		elapsed.Round(time.Millisecond), float64(i)/elapsed.Seconds())
	report("after filling")

	qstart := time.Now()
	for range 50 {
		page, err := db.Changes(ctx, store.ChangeQuery{Cluster: "c1", Namespace: "ns-07", Risk: []string{"image"}})
		if err != nil || len(page.Items) == 0 {
			t.Fatal(err)
		}
		if _, err := db.Changes(ctx, store.ChangeQuery{Cluster: "c1", UID: "uid-00042"}); err != nil {
			t.Fatal(err)
		}
		if _, err := db.VersionAt(ctx, "c1", "uid-00042", t0.Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("150 page queries in %v", time.Since(qstart).Round(time.Millisecond))
	n := 0
	lstart := time.Now()
	if err := db.Latest(ctx, "c1", func(store.Version) error { n++; return nil }); err != nil {
		t.Fatal(err)
	}
	t.Logf("Latest over %d objects in %v", n, time.Since(lstart).Round(time.Millisecond))
	report("after queries")
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	t.Logf("HeapSys %d HeapIdle %d HeapReleased %d StackSys %d OtherSys %d MSpanSys %d GCSys %d TotalAlloc %d Mallocs %d",
		m.HeapSys>>20, m.HeapIdle>>20, m.HeapReleased>>20, m.StackSys>>20, m.OtherSys>>20, m.MSpanSys>>20, m.GCSys>>20, m.TotalAlloc>>20, m.Mallocs)
}

// rssNow is the process's resident size in bytes now, from ps.
func rssNow() int64 {
	out, err := exec.Command("ps", "-o", "rss=", "-p", strconv.Itoa(os.Getpid())).Output()
	if err != nil {
		return 0
	}
	kib, _ := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
	return kib * 1024
}

// maxRSS is the process's peak resident size in bytes.
func maxRSS() int64 {
	var ru syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &ru); err != nil {
		return 0
	}
	if runtime.GOOS == "darwin" {
		return int64(ru.Maxrss) // bytes on macOS
	}
	return int64(ru.Maxrss) * 1024 // KiB on Linux
}

// deploymentJSON is a Deployment as the ledger keeps it, with %d for the
// image tag so objects differ.
func deploymentJSON() string {
	return `{"apiVersion":"apps/v1","kind":"Deployment","metadata":{"name":"web","namespace":"shop",` +
		`"labels":{"app.kubernetes.io/name":"web","app.kubernetes.io/instance":"shop","app.kubernetes.io/managed-by":"Helm",` +
		`"helm.sh/chart":"web-1.4.2"},"annotations":{"meta.helm.sh/release-name":"shop","meta.helm.sh/release-namespace":"shop"}},` +
		`"spec":{"replicas":3,"selector":{"matchLabels":{"app.kubernetes.io/name":"web"}},"strategy":{"type":"RollingUpdate",` +
		`"rollingUpdate":{"maxSurge":"25%%","maxUnavailable":"25%%"}},"template":{"metadata":{"labels":{"app.kubernetes.io/name":"web"}},` +
		`"spec":{"serviceAccountName":"web","containers":[{"name":"web","image":"registry.example.com/shop/web:1.%d",` +
		`"ports":[{"name":"http","containerPort":8080}],"env":[{"name":"LOG_LEVEL","value":"info"},{"name":"DB_HOST","valueFrom":` +
		`{"configMapKeyRef":{"name":"web-config","key":"db_host"}}},{"name":"DB_PASSWORD","valueFrom":{"secretKeyRef":` +
		`{"name":"web-db","key":"password"}}}],"resources":{"requests":{"cpu":"100m","memory":"128Mi"},"limits":{"memory":"256Mi"}},` +
		`"readinessProbe":{"httpGet":{"path":"/ready","port":"http"},"periodSeconds":5},"livenessProbe":{"httpGet":` +
		`{"path":"/healthz","port":"http"},"periodSeconds":10},"volumeMounts":[{"name":"config","mountPath":"/etc/web"}]}],` +
		`"volumes":[{"name":"config","configMap":{"name":"web-config"}}]}}}}`
}
