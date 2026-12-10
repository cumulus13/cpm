package main

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type Entry struct {
	ID        int64  `json:"id"`
	UID       string `json:"uid"` // globally unique, assigned by the creating device
	Text      string `json:"text"`
	Kind      string `json:"kind"`
	Host      string `json:"host"`
	OS        string `json:"os"`
	Source    string `json:"source"`
	Device    string `json:"device"`
	Pinned    bool   `json:"pinned"`
	Deleted   bool   `json:"deleted,omitempty"` // tombstone (text is empty)
	Rev       int64  `json:"rev"`               // server-wide change counter, the sync cursor
	CreatedAt int64  `json:"created_at"`
}

type Query struct {
	Q, Source, Host, Kind, Device string
	From, To                      int64
	Pinned                        bool
	Page, Per                     int
}

type DayCount struct {
	Day   string `json:"day"`
	Count int64  `json:"count"`
}

type Stats struct {
	Total   int64            `json:"total"`
	Today   int64            `json:"today"`
	Pinned  int64            `json:"pinned"`
	Bytes   int64            `json:"bytes"`
	Days    []DayCount       `json:"days"`
	Sources map[string]int64 `json:"sources"`
	Hosts   map[string]int64 `json:"hosts"`
}

type Settings struct {
	RetentionDays  int    `json:"retention_days"`
	MaxEntries     int    `json:"max_entries"`
	GrowlEnabled   bool   `json:"growl_enabled"`
	GrowlHost      string `json:"growl_host"`
	MonitorEnabled bool   `json:"monitor_enabled"`
}

type Store struct {
	db   *sql.DB
	kind string // sqlite | postgres | mysql
}

func normDriver(d string) (kind string, err error) {
	switch strings.ToLower(d) {
	case "", "sqlite", "sqlite3":
		return "sqlite", nil
	case "postgres", "postgresql", "psql", "pg":
		return "postgres", nil
	case "mysql", "mariadb":
		return "mysql", nil
	}
	return "", fmt.Errorf("unsupported db driver %q (use sqlite, postgres or mysql)", d)
}

func OpenStore(cfg *Config) (*Store, error) {
	kind, err := normDriver(cfg.DB.Driver)
	if err != nil {
		return nil, err
	}
	dsn := cfg.DB.DSN
	if kind == "sqlite" {
		if dsn == "" {
			dsn = filepath.Join(ConfigDir(), "cpm.db")
		}
		if err := os.MkdirAll(filepath.Dir(dsn), 0o700); err != nil {
			return nil, err
		}
		if !strings.Contains(dsn, "?") {
			dsn += "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)"
		}
	}
	db, err := sql.Open(kind, dsn)
	if err != nil {
		return nil, err
	}
	db.SetConnMaxLifetime(time.Hour)
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, err
	}
	s := &Store{db: db, kind: kind}
	if err := s.migrateAll(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) q(query string) string {
	if s.kind != "postgres" {
		return query
	}
	var b strings.Builder
	n := 0
	for _, c := range query {
		if c == '?' {
			n++
			fmt.Fprintf(&b, "$%d", n)
		} else {
			b.WriteRune(c)
		}
	}
	return b.String()
}

// Versioned, idempotent migrations. The applied version is stored in settings("schema").
// Add new migrations to the end of the slice; never edit old ones.
var migrations = []func(*Store) error{migrateV1, migrateV2}

func (s *Store) schemaVersion() int {
	v, ok := s.getSetting("schema")
	if !ok {
		return 0
	}
	n, _ := strconv.Atoi(v)
	return n
}

func (s *Store) migrateAll() error {
	for v := s.schemaVersion(); v < len(migrations); v++ {
		if err := migrations[v](s); err != nil {
			return fmt.Errorf("migration to v%d: %w", v+1, err)
		}
		if err := s.setSetting("schema", strconv.Itoa(v+1)); err != nil {
			return err
		}
	}
	return nil
}

// execTolerant runs DDL that may already be applied (another process migrating at the same time).
func (s *Store) execTolerant(stmt string) error {
	_, err := s.db.Exec(stmt)
	if err == nil {
		return nil
	}
	m := strings.ToLower(err.Error())
	if strings.Contains(m, "duplicate column") || strings.Contains(m, "already exists") || strings.Contains(m, "duplicate key name") {
		return nil
	}
	return err
}

func (s *Store) idType() string {
	return map[string]string{
		"sqlite":   "INTEGER PRIMARY KEY AUTOINCREMENT",
		"postgres": "BIGSERIAL PRIMARY KEY",
		"mysql":    "BIGINT AUTO_INCREMENT PRIMARY KEY",
	}[s.kind]
}

func (s *Store) textType() string {
	if s.kind == "mysql" {
		return "LONGTEXT"
	}
	return "TEXT"
}

func migrateV1(s *Store) error {
	id, text := s.idType(), s.textType()
	for _, st := range []string{
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS entries(id %s, content %s NOT NULL, kind VARCHAR(32) NOT NULL DEFAULT 'path', host VARCHAR(190) NOT NULL DEFAULT '', os VARCHAR(32) NOT NULL DEFAULT '', source VARCHAR(32) NOT NULL DEFAULT 'cli', pinned INTEGER NOT NULL DEFAULT 0, created_at BIGINT NOT NULL)`, id, text),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS users(id %s, name VARCHAR(190) NOT NULL UNIQUE, salt VARCHAR(64) NOT NULL, hash VARCHAR(128) NOT NULL, created_at BIGINT NOT NULL)`, id),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS tokens(id %s, name VARCHAR(190) NOT NULL, hash VARCHAR(64) NOT NULL UNIQUE, created_at BIGINT NOT NULL, expires BIGINT NOT NULL DEFAULT 0)`, id),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS settings(k VARCHAR(100) PRIMARY KEY, v %s NOT NULL)`, text),
	} {
		if _, err := s.db.Exec(st); err != nil {
			return err
		}
	}
	return s.execTolerant(`CREATE INDEX idx_entries_created ON entries(created_at)`)
}

// migrateV2 adds what multi-device sync needs: a global uid, the originating device, a
// change counter (rev) and soft deletes. Existing rows are backfilled.
func migrateV2(s *Store) error {
	for _, st := range []string{
		`ALTER TABLE entries ADD COLUMN uid VARCHAR(32) NOT NULL DEFAULT ''`,
		`ALTER TABLE entries ADD COLUMN device VARCHAR(190) NOT NULL DEFAULT ''`,
		`ALTER TABLE entries ADD COLUMN rev BIGINT NOT NULL DEFAULT 0`,
		`ALTER TABLE entries ADD COLUMN deleted INTEGER NOT NULL DEFAULT 0`,
		`CREATE TABLE IF NOT EXISTS counters(k VARCHAR(50) PRIMARY KEY, n BIGINT NOT NULL)`,
	} {
		if err := s.execTolerant(st); err != nil {
			return err
		}
	}
	if _, err := s.db.Exec(s.q(`UPDATE entries SET rev = id WHERE rev = 0`)); err != nil {
		return err
	}
	rows, err := s.db.Query(`SELECT id FROM entries WHERE uid = ''`)
	if err != nil {
		return err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if len(ids) > 0 {
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		for _, id := range ids {
			if _, err := tx.Exec(s.q(`UPDATE entries SET uid = ? WHERE id = ?`), randHex(16), id); err != nil {
				tx.Rollback()
				return err
			}
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM counters WHERE k = 'rev'`).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		var max int64
		if err := s.db.QueryRow(`SELECT COALESCE(MAX(rev),0) FROM entries`).Scan(&max); err != nil {
			return err
		}
		if _, err := s.db.Exec(s.q(`INSERT INTO counters(k,n) VALUES('rev', ?)`), max); err != nil {
			return err
		}
	}
	if err := s.execTolerant(`CREATE UNIQUE INDEX idx_entries_uid ON entries(uid)`); err != nil {
		return err
	}
	return s.execTolerant(`CREATE INDEX idx_entries_rev ON entries(rev)`)
}

// ---- entries ----

const entryCols = "id,content,kind,host,os,source,pinned,created_at,uid,device,rev,deleted"

func scanEntry(sc interface{ Scan(...any) error }) (Entry, error) {
	var e Entry
	var p, d int
	err := sc.Scan(&e.ID, &e.Text, &e.Kind, &e.Host, &e.OS, &e.Source, &p, &e.CreatedAt, &e.UID, &e.Device, &e.Rev, &d)
	e.Pinned, e.Deleted = p == 1, d == 1
	return e, err
}

// begin starts a write transaction and takes the write lock immediately (SQLite would otherwise
// fail a read-then-write upgrade with SQLITE_BUSY when writers race).
func (s *Store) begin() (*sql.Tx, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(s.q("UPDATE counters SET n = n WHERE k = ?"), "rev"); err != nil {
		tx.Rollback()
		return nil, err
	}
	return tx, nil
}

func (s *Store) nextRev(tx *sql.Tx) (int64, error) {
	if _, err := tx.Exec(s.q("UPDATE counters SET n = n + 1 WHERE k = ?"), "rev"); err != nil {
		return 0, err
	}
	var n int64
	err := tx.QueryRow(s.q("SELECT n FROM counters WHERE k = ?"), "rev").Scan(&n)
	return n, err
}

func (s *Store) CurrentRev() int64 {
	var n int64
	_ = s.db.QueryRow(s.q("SELECT n FROM counters WHERE k = ?"), "rev").Scan(&n)
	return n
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

func fillDefaults(e *Entry) {
	if e.UID == "" {
		e.UID = randHex(16)
	}
	if e.CreatedAt == 0 {
		e.CreatedAt = time.Now().Unix()
	}
	if e.Kind == "" {
		e.Kind = "path"
	}
	if e.Source == "" {
		e.Source = "cli"
	}
}

func insertTx(s *Store, tx *sql.Tx, e *Entry) error {
	rev, err := s.nextRev(tx)
	if err != nil {
		return err
	}
	e.Rev = rev
	_, err = tx.Exec(s.q(`INSERT INTO entries(content,kind,host,os,source,device,pinned,deleted,rev,uid,created_at) VALUES(?,?,?,?,?,?,?,0,?,?,?)`),
		e.Text, e.Kind, e.Host, e.OS, e.Source, e.Device, b2i(e.Pinned), rev, e.UID, e.CreatedAt)
	return err
}

// Insert stores a new entry and returns it with its uid, rev and id filled in.
func (s *Store) Insert(e Entry) (Entry, error) {
	fillDefaults(&e)
	tx, err := s.begin()
	if err != nil {
		return e, err
	}
	if err := insertTx(s, tx, &e); err != nil {
		tx.Rollback()
		return e, err
	}
	if err := tx.Commit(); err != nil {
		return e, err
	}
	_ = s.db.QueryRow(s.q("SELECT id FROM entries WHERE uid = ?"), e.UID).Scan(&e.ID)
	return e, nil
}

func (s *Store) Add(e Entry) error { _, err := s.Insert(e); return err }

// Upsert merges entries pushed by devices. It is idempotent per uid: unknown uids are inserted,
// known ones only change pinned/deleted (text is immutable; deletion is sticky). Returns the
// entries that were newly inserted.
func (s *Store) Upsert(es []Entry, device string) ([]Entry, error) {
	tx, err := s.begin()
	if err != nil {
		return nil, err
	}
	var inserted []Entry
	for _, e := range es {
		if len(e.Text) > 1<<20 || len(e.UID) > 32 {
			continue
		}
		if e.Device == "" {
			e.Device = device
		}
		if now := time.Now().Unix(); e.CreatedAt == 0 || e.CreatedAt > now+300 {
			e.CreatedAt = now // never trust a clock that is far in the future
		}
		fillDefaults(&e)
		var id int64
		var pinned, deleted int
		err := tx.QueryRow(s.q("SELECT id, pinned, deleted FROM entries WHERE uid = ?"), e.UID).Scan(&id, &pinned, &deleted)
		switch {
		case err == nil:
			delNow := e.Deleted && deleted == 0
			if b2i(e.Pinned) == pinned && !delNow {
				continue
			}
			rev, err := s.nextRev(tx)
			if err != nil {
				tx.Rollback()
				return nil, err
			}
			if delNow {
				_, err = tx.Exec(s.q("UPDATE entries SET deleted = 1, content = '', pinned = 0, rev = ? WHERE id = ?"), rev, id)
			} else if deleted == 0 {
				_, err = tx.Exec(s.q("UPDATE entries SET pinned = ?, rev = ? WHERE id = ?"), b2i(e.Pinned), rev, id)
			}
			if err != nil {
				tx.Rollback()
				return nil, err
			}
		case errors.Is(err, sql.ErrNoRows):
			if e.Deleted || e.Text == "" {
				continue
			}
			if err := insertTx(s, tx, &e); err != nil {
				tx.Rollback()
				return nil, err
			}
			inserted = append(inserted, e)
		default:
			tx.Rollback()
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return inserted, nil
}

// Since returns entries (including tombstones) changed after rev, oldest change first.
func (s *Store) Since(rev int64, limit int) ([]Entry, error) {
	if limit <= 0 || limit > 1000 {
		limit = 500
	}
	rows, err := s.db.Query(s.q("SELECT "+entryCols+" FROM entries WHERE rev > ? ORDER BY rev ASC LIMIT ?"), rev, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Entry{}
	for rows.Next() {
		e, err := scanEntry(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *Store) where(q Query) (string, []any) {
	w := []string{"deleted = 0"}
	var a []any
	if q.Q != "" {
		w = append(w, "LOWER(content) LIKE ?")
		a = append(a, "%"+strings.ToLower(q.Q)+"%")
	}
	for col, v := range map[string]string{"source": q.Source, "host": q.Host, "kind": q.Kind, "device": q.Device} {
		if v != "" {
			w = append(w, col+" = ?")
			a = append(a, v)
		}
	}
	if q.From > 0 {
		w = append(w, "created_at >= ?")
		a = append(a, q.From)
	}
	if q.To > 0 {
		w = append(w, "created_at <= ?")
		a = append(a, q.To)
	}
	if q.Pinned {
		w = append(w, "pinned = 1")
	}
	return " WHERE " + strings.Join(w, " AND "), a
}

func (s *Store) List(q Query) ([]Entry, int, error) {
	if q.Per <= 0 || q.Per > 200 {
		q.Per = 25
	}
	if q.Page < 1 {
		q.Page = 1
	}
	w, args := s.where(q)
	var total int
	if err := s.db.QueryRow(s.q("SELECT COUNT(*) FROM entries"+w), args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	args = append(args, q.Per, (q.Page-1)*q.Per)
	rows, err := s.db.Query(s.q("SELECT "+entryCols+" FROM entries"+w+" ORDER BY created_at DESC, id DESC LIMIT ? OFFSET ?"), args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []Entry{}
	for rows.Next() {
		e, err := scanEntry(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, e)
	}
	return out, total, rows.Err()
}

// Delete is a soft delete so other devices learn about it through sync.
func (s *Store) Delete(id int64) error {
	tx, err := s.begin()
	if err != nil {
		return err
	}
	rev, err := s.nextRev(tx)
	if err == nil {
		_, err = tx.Exec(s.q("UPDATE entries SET deleted = 1, content = '', pinned = 0, rev = ? WHERE id = ? AND deleted = 0"), rev, id)
	}
	if err != nil {
		tx.Rollback()
		return err
	}
	return tx.Commit()
}

func (s *Store) SetPinned(id int64, pinned bool) error {
	tx, err := s.begin()
	if err != nil {
		return err
	}
	rev, err := s.nextRev(tx)
	if err == nil {
		_, err = tx.Exec(s.q("UPDATE entries SET pinned = ?, rev = ? WHERE id = ? AND deleted = 0"), b2i(pinned), rev, id)
	}
	if err != nil {
		tx.Rollback()
		return err
	}
	return tx.Commit()
}

func (s *Store) Stats() (Stats, error) {
	st := Stats{Sources: map[string]int64{}, Hosts: map[string]int64{}}
	now := time.Now()
	midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	if err := s.db.QueryRow(`SELECT COUNT(*), COALESCE(SUM(LENGTH(content)),0), COALESCE(SUM(pinned),0) FROM entries WHERE deleted = 0`).Scan(&st.Total, &st.Bytes, &st.Pinned); err != nil {
		return st, err
	}
	if err := s.db.QueryRow(s.q(`SELECT COUNT(*) FROM entries WHERE deleted = 0 AND created_at >= ?`), midnight.Unix()).Scan(&st.Today); err != nil {
		return st, err
	}
	for col, dst := range map[string]map[string]int64{"source": st.Sources, "host": st.Hosts} {
		rows, err := s.db.Query(fmt.Sprintf(`SELECT %s, COUNT(*) FROM entries WHERE deleted = 0 GROUP BY %s ORDER BY COUNT(*) DESC LIMIT 10`, col, col))
		if err != nil {
			return st, err
		}
		for rows.Next() {
			var k string
			var n int64
			if err := rows.Scan(&k, &n); err != nil {
				rows.Close()
				return st, err
			}
			dst[k] = n
		}
		rows.Close()
	}
	const days = 14
	start := midnight.AddDate(0, 0, -(days - 1))
	buckets := map[string]int64{}
	rows, err := s.db.Query(s.q(`SELECT created_at FROM entries WHERE deleted = 0 AND created_at >= ?`), start.Unix())
	if err != nil {
		return st, err
	}
	defer rows.Close()
	for rows.Next() {
		var ts int64
		if err := rows.Scan(&ts); err != nil {
			return st, err
		}
		buckets[time.Unix(ts, 0).In(now.Location()).Format("2006-01-02")]++
	}
	for i := 0; i < days; i++ {
		d := start.AddDate(0, 0, i).Format("2006-01-02")
		st.Days = append(st.Days, DayCount{d, buckets[d]})
	}
	return st, rows.Err()
}

// Prune applies retention. Pinned entries are never removed. Removed rows are not announced to
// devices; each device applies its own retention.
func (s *Store) Prune(days, max int) (int64, error) {
	var total int64
	if days > 0 {
		cut := time.Now().AddDate(0, 0, -days).Unix()
		r, err := s.db.Exec(s.q("DELETE FROM entries WHERE pinned = 0 AND created_at < ?"), cut)
		if err != nil {
			return total, err
		}
		n, _ := r.RowsAffected()
		total += n
	}
	if max > 0 {
		var edge int64
		err := s.db.QueryRow(s.q("SELECT id FROM entries WHERE pinned = 0 AND deleted = 0 ORDER BY id DESC LIMIT 1 OFFSET ?"), max).Scan(&edge)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return total, err
		}
		if err == nil {
			r, err := s.db.Exec(s.q("DELETE FROM entries WHERE pinned = 0 AND id <= ?"), edge)
			if err != nil {
				return total, err
			}
			n, _ := r.RowsAffected()
			total += n
		}
	}
	_, _ = s.db.Exec(s.q("DELETE FROM tokens WHERE expires > 0 AND expires < ?"), time.Now().Unix())
	return total, nil
}

// ---- settings ----

func (s *Store) getSetting(k string) (string, bool) {
	var v string
	if err := s.db.QueryRow(s.q("SELECT v FROM settings WHERE k = ?"), k).Scan(&v); err != nil {
		return "", false
	}
	return v, true
}

func (s *Store) setSetting(k, v string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	if _, err := tx.Exec(s.q("DELETE FROM settings WHERE k = ?"), k); err != nil {
		tx.Rollback()
		return err
	}
	if _, err := tx.Exec(s.q("INSERT INTO settings(k,v) VALUES(?,?)"), k, v); err != nil {
		tx.Rollback()
		return err
	}
	return tx.Commit()
}

func (s *Store) LoadSettings(cfg *Config) Settings {
	st := Settings{cfg.Retention.Days, cfg.Retention.MaxEntries, cfg.Growl.Enabled, cfg.Growl.Host, cfg.Monitor.Enabled}
	if v, ok := s.getSetting("retention_days"); ok {
		st.RetentionDays, _ = strconv.Atoi(v)
	}
	if v, ok := s.getSetting("max_entries"); ok {
		st.MaxEntries, _ = strconv.Atoi(v)
	}
	if v, ok := s.getSetting("growl_enabled"); ok {
		st.GrowlEnabled = v == "true"
	}
	if v, ok := s.getSetting("growl_host"); ok {
		st.GrowlHost = v
	}
	if v, ok := s.getSetting("monitor_enabled"); ok {
		st.MonitorEnabled = v == "true"
	}
	return st
}

func (s *Store) SaveSettings(st Settings) error {
	for k, v := range map[string]string{
		"retention_days":  strconv.Itoa(st.RetentionDays),
		"max_entries":     strconv.Itoa(st.MaxEntries),
		"growl_enabled":   strconv.FormatBool(st.GrowlEnabled),
		"growl_host":      st.GrowlHost,
		"monitor_enabled": strconv.FormatBool(st.MonitorEnabled),
	} {
		if err := s.setSetting(k, v); err != nil {
			return err
		}
	}
	return nil
}

// ---- users & tokens ----

func (s *Store) SetUser(name, pw string) error {
	salt := randHex(16)
	h := hashPassword(pw, []byte(salt))
	r, err := s.db.Exec(s.q("UPDATE users SET salt = ?, hash = ? WHERE name = ?"), salt, h, name)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n > 0 {
		return nil
	}
	_, err = s.db.Exec(s.q("INSERT INTO users(name,salt,hash,created_at) VALUES(?,?,?,?)"), name, salt, h, time.Now().Unix())
	return err
}

func (s *Store) UserCount() int {
	var n int
	_ = s.db.QueryRow("SELECT COUNT(*) FROM users").Scan(&n)
	return n
}

func (s *Store) VerifyUser(name, pw string) bool {
	var salt, hash string
	err := s.db.QueryRow(s.q("SELECT salt, hash FROM users WHERE name = ?"), name).Scan(&salt, &hash)
	if err != nil { // burn comparable time to avoid user enumeration
		hashPassword(pw, []byte("00000000000000000000000000000000"))
		return false
	}
	return equalHex(hashPassword(pw, []byte(salt)), hash)
}

type TokenInfo struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	CreatedAt int64  `json:"created_at"`
}

// NewToken returns the raw token once; only its hash is stored.
func (s *Store) NewToken(name string, ttl time.Duration) (string, error) {
	raw := "cpm_" + randHex(24)
	var exp int64
	if ttl > 0 {
		exp = time.Now().Add(ttl).Unix()
	}
	_, err := s.db.Exec(s.q("INSERT INTO tokens(name,hash,created_at,expires) VALUES(?,?,?,?)"), name, sha256Hex(raw), time.Now().Unix(), exp)
	return raw, err
}

func (s *Store) CheckToken(raw string) (string, bool) {
	if raw == "" {
		return "", false
	}
	var name string
	var exp int64
	if err := s.db.QueryRow(s.q("SELECT name, expires FROM tokens WHERE hash = ?"), sha256Hex(raw)).Scan(&name, &exp); err != nil {
		return "", false
	}
	if exp > 0 && exp < time.Now().Unix() {
		return "", false
	}
	return name, true
}

func (s *Store) ListTokens() ([]TokenInfo, error) {
	rows, err := s.db.Query("SELECT id, name, created_at FROM tokens WHERE name NOT LIKE 'session:%' ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TokenInfo{}
	for rows.Next() {
		var t TokenInfo
		if err := rows.Scan(&t.ID, &t.Name, &t.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) DeleteToken(id int64) error {
	_, err := s.db.Exec(s.q("DELETE FROM tokens WHERE id = ? AND name NOT LIKE 'session:%'"), id)
	return err
}

// MonitorEnabled is a cheap single-key read used by the monitor loop.
func (s *Store) MonitorEnabled(cfg *Config) bool {
	if v, ok := s.getSetting("monitor_enabled"); ok {
		return v == "true"
	}
	return cfg.Monitor.Enabled
}

// Latest returns the newest entry, if any.
func (s *Store) Latest() (Entry, bool) {
	items, _, err := s.List(Query{Page: 1, Per: 1})
	if err != nil || len(items) == 0 {
		return Entry{}, false
	}
	return items[0], true
}
