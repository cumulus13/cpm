package main

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// Set CPM_TEST_DRIVER (postgres|mysql) and CPM_TEST_DSN to run the whole suite against a server
// database; its cpm tables are dropped before every test.
func testCfg(t *testing.T) *Config {
	t.Helper()
	cfg := DefaultConfig()
	if dsn := os.Getenv("CPM_TEST_DSN"); dsn != "" {
		cfg.DB.Driver, cfg.DB.DSN = os.Getenv("CPM_TEST_DRIVER"), dsn
		kind, err := normDriver(cfg.DB.Driver)
		if err != nil {
			t.Fatal(err)
		}
		db, err := sql.Open(kind, dsn)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		for _, tbl := range []string{"entries", "users", "tokens", "settings", "counters"} {
			if _, err := db.Exec("DROP TABLE IF EXISTS " + tbl); err != nil {
				t.Fatal(err)
			}
		}
		return cfg
	}
	cfg.DB.DSN = "file:" + filepath.ToSlash(filepath.Join(t.TempDir(), "t.db")) + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)"
	return cfg
}

func openTestStore(t *testing.T) *Store {
	t.Helper()
	st, err := OpenStore(testCfg(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func TestMigrateFromV1(t *testing.T) {
	cfg := testCfg(t)
	kind, _ := normDriver(cfg.DB.Driver)
	raw, err := sql.Open(kind, cfg.DB.DSN)
	if err != nil {
		t.Fatal(err)
	}
	old := &Store{db: raw, kind: kind}
	if err := migrateV1(old); err != nil { // a database as the first release left it
		t.Fatal(err)
	}
	for i := 1; i <= 3; i++ {
		if _, err := raw.Exec(old.q(`INSERT INTO entries(content,kind,host,os,source,pinned,created_at) VALUES(?,?,?,?,?,0,?)`),
			fmt.Sprintf("legacy-%d", i), "path", "h", "linux", "cli", 1000+i); err != nil {
			t.Fatal(err)
		}
	}
	if err := old.setSetting("schema", "1"); err != nil {
		t.Fatal(err)
	}
	raw.Close()

	st, err := OpenStore(cfg) // must auto-migrate to the latest version
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if v := st.schemaVersion(); v != len(migrations) {
		t.Fatalf("schema version %d, want %d", v, len(migrations))
	}
	items, total, err := st.List(Query{Per: 50})
	if err != nil || total != 3 {
		t.Fatalf("list: %v total=%d", err, total)
	}
	seen := map[string]bool{}
	for _, e := range items {
		if e.UID == "" || seen[e.UID] || e.Rev != e.ID {
			t.Fatalf("bad backfill: %+v", e)
		}
		seen[e.UID] = true
	}
	if st.CurrentRev() != 3 {
		t.Fatalf("rev counter %d, want 3", st.CurrentRev())
	}
	e, err := st.Insert(Entry{Text: "new", Device: "d"})
	if err != nil || e.Rev != 4 || e.ID == 0 {
		t.Fatalf("insert after migration: %+v %v", e, err)
	}
	st.Close()
	st2, err := OpenStore(cfg) // second open: nothing to do, still fine
	if err != nil {
		t.Fatal(err)
	}
	st2.Close()
}

func TestInsertSinceDeletePin(t *testing.T) {
	st := openTestStore(t)
	a, _ := st.Insert(Entry{Text: "a", Device: "d1"})
	b, _ := st.Insert(Entry{Text: "b", Device: "d1"})
	c, _ := st.Insert(Entry{Text: "c", Device: "d2"})
	if !(a.Rev < b.Rev && b.Rev < c.Rev) || a.ID == 0 {
		t.Fatalf("revs not increasing: %d %d %d", a.Rev, b.Rev, c.Rev)
	}
	if err := st.SetPinned(a.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := st.Delete(b.ID); err != nil {
		t.Fatal(err)
	}
	items, total, _ := st.List(Query{Per: 50})
	if total != 2 || len(items) != 2 {
		t.Fatalf("deleted entry still listed: %+v", items)
	}
	ch, err := st.Since(c.Rev, 100) // changes after c: the pin and the tombstone
	if err != nil || len(ch) != 2 {
		t.Fatalf("since: %v %+v", err, ch)
	}
	if !ch[0].Pinned || ch[0].UID != a.UID || !ch[1].Deleted || ch[1].Text != "" || ch[1].UID != b.UID {
		t.Fatalf("unexpected changes: %+v", ch)
	}
	if ch[0].Rev >= ch[1].Rev {
		t.Fatal("changes not ordered by rev")
	}
	if got, _, _ := st.List(Query{Device: "d2"}); len(got) != 1 || got[0].UID != c.UID {
		t.Fatalf("device filter: %+v", got)
	}
	stats, err := st.Stats()
	if err != nil || stats.Total != 2 || stats.Pinned != 1 {
		t.Fatalf("stats ignore tombstones? %+v %v", stats, err)
	}
}

func TestUpsertIdempotent(t *testing.T) {
	st := openTestStore(t)
	e := Entry{UID: "u-1", Text: "from phone", Source: "monitor", CreatedAt: time.Now().Unix()}
	ins, err := st.Upsert([]Entry{e, e}, "phone")
	if err != nil || len(ins) != 1 {
		t.Fatalf("first upsert: %v %d", err, len(ins))
	}
	rev := st.CurrentRev()
	if ins, _ := st.Upsert([]Entry{e}, "phone"); len(ins) != 0 || st.CurrentRev() != rev {
		t.Fatal("re-push must be a no-op")
	}
	e.Pinned = true
	st.Upsert([]Entry{e}, "phone")
	if st.CurrentRev() != rev+1 {
		t.Fatal("pin change must bump rev")
	}
	e.Deleted = true
	st.Upsert([]Entry{e}, "phone")
	e.Deleted, e.Pinned = false, true
	st.Upsert([]Entry{e}, "phone") // deletion is sticky
	all, _ := st.Since(0, 10)
	if len(all) != 1 || !all[0].Deleted || all[0].Text != "" || all[0].Device != "phone" {
		t.Fatalf("tombstone expected: %+v", all)
	}
	st.Upsert([]Entry{{UID: "never-seen", Deleted: true}}, "phone") // delete of unknown uid is ignored
	st.Upsert([]Entry{{UID: "future", Text: "x", CreatedAt: time.Now().Unix() + 86400*365}}, "phone")
	got, _ := st.Since(0, 10)
	for _, g := range got {
		if g.UID == "never-seen" {
			t.Fatal("tombstone for unknown uid stored")
		}
		if g.UID == "future" && g.CreatedAt > time.Now().Unix()+10 {
			t.Fatal("future timestamp not clamped")
		}
	}
}

func TestPruneKeepsPinned(t *testing.T) {
	st := openTestStore(t)
	old := time.Now().AddDate(0, 0, -100).Unix()
	st.Insert(Entry{Text: "old", CreatedAt: old})
	p, _ := st.Insert(Entry{Text: "old pinned", CreatedAt: old})
	st.SetPinned(p.ID, true)
	for i := 0; i < 5; i++ {
		st.Insert(Entry{Text: fmt.Sprintf("n%d", i)})
	}
	n, err := st.Prune(90, 3)
	if err != nil || n != 3 { // 1 old by age, 2 by max_entries
		t.Fatalf("pruned %d, err %v", n, err)
	}
	_, total, _ := st.List(Query{Per: 50})
	if total != 4 { // pinned + newest 3
		t.Fatalf("remaining %d", total)
	}
}

func TestConcurrentWriters(t *testing.T) {
	st := openTestStore(t)
	var wg sync.WaitGroup
	errs := make(chan error, 200)
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 25; i++ {
				if _, err := st.Insert(Entry{Text: fmt.Sprintf("g%d-%d", g, i)}); err != nil {
					errs <- err
				}
			}
		}(g)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	all, err := st.Since(0, 1000)
	if err != nil || len(all) != 200 {
		t.Fatalf("got %d entries, err %v", len(all), err)
	}
	for i, e := range all {
		if e.Rev != int64(i+1) {
			t.Fatalf("rev gap at %d: %d", i, e.Rev)
		}
	}
}

func TestSearchFilterPaginate(t *testing.T) {
	st := openTestStore(t)
	for i := 0; i < 30; i++ {
		src := "cli"
		if i%3 == 0 {
			src = "monitor"
		}
		st.Insert(Entry{Text: fmt.Sprintf("Item-%02d", i), Source: src, CreatedAt: int64(1000 + i)})
	}
	items, total, _ := st.List(Query{Q: "item-1", Per: 5, Page: 2})
	if total != 10 || len(items) != 5 {
		t.Fatalf("search/paginate: total=%d len=%d", total, len(items))
	}
	_, total, _ = st.List(Query{Source: "monitor", Per: 50})
	if total != 10 {
		t.Fatalf("source filter total=%d", total)
	}
}
