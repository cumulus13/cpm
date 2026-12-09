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
	Text      string `json:"text"`
	Kind      string `json:"kind"`
	Host      string `json:"host"`
	OS        string `json:"os"`
	Source    string `json:"source"`
	Pinned    bool   `json:"pinned"`
	CreatedAt int64  `json:"created_at"`
}

type Query struct {
	Q, Source, Host, Kind string
	From, To              int64
	Pinned                bool
	Page, Per             int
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

const schemaVersion = "1"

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
	// Migrating costs several statements; do it once and remember.
	if v, ok := s.getSetting("schema"); !ok || v != schemaVersion {
		if err := s.migrate(); err != nil {
			db.Close()
			return nil, err
		}
		_ = s.setSetting("schema", schemaVersion)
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

func (s *Store) migrate() error {
	id := map[string]string{
		"sqlite":   "INTEGER PRIMARY KEY AUTOINCREMENT",
		"postgres": "BIGSERIAL PRIMARY KEY",
		"mysql":    "BIGINT AUTO_INCREMENT PRIMARY KEY",
	}[s.kind]
	text := "TEXT"
	if s.kind == "mysql" {
		text = "LONGTEXT"
	}
	stmts := []string{
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS entries(id %s, content %s NOT NULL, kind VARCHAR(32) NOT NULL DEFAULT 'path', host VARCHAR(190) NOT NULL DEFAULT '', os VARCHAR(32) NOT NULL DEFAULT '', source VARCHAR(32) NOT NULL DEFAULT 'cli', pinned INTEGER NOT NULL DEFAULT 0, created_at BIGINT NOT NULL)`, id, text),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS users(id %s, name VARCHAR(190) NOT NULL UNIQUE, salt VARCHAR(64) NOT NULL, hash VARCHAR(128) NOT NULL, created_at BIGINT NOT NULL)`, id),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS tokens(id %s, name VARCHAR(190) NOT NULL, hash VARCHAR(64) NOT NULL UNIQUE, created_at BIGINT NOT NULL, expires BIGINT NOT NULL DEFAULT 0)`, id),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS settings(k VARCHAR(100) PRIMARY KEY, v %s NOT NULL)`, text),
	}
	for _, st := range stmts {
		if _, err := s.db.Exec(st); err != nil {
			return fmt.Errorf("migrate: %w", err)
		}
	}
	// Index creation is not idempotent on MySQL; a duplicate error is harmless.
	_, _ = s.db.Exec(`CREATE INDEX idx_entries_created ON entries(created_at)`)
	return nil
}

// ---- entries ----

func (s *Store) Add(e Entry) error {
	if e.CreatedAt == 0 {
		e.CreatedAt = time.Now().Unix()
	}
	if e.Kind == "" {
		e.Kind = "path"
	}
	if e.Source == "" {
		e.Source = "cli"
	}
	_, err := s.db.Exec(s.q(`INSERT INTO entries(content,kind,host,os,source,pinned,created_at) VALUES(?,?,?,?,?,0,?)`),
		e.Text, e.Kind, e.Host, e.OS, e.Source, e.CreatedAt)
	return err
}

func (s *Store) where(q Query) (string, []any) {
	var w []string
	var a []any
	if q.Q != "" {
		w = append(w, "LOWER(content) LIKE ?")
		a = append(a, "%"+strings.ToLower(q.Q)+"%")
	}
	for col, v := range map[string]string{"source": q.Source, "host": q.Host, "kind": q.Kind} {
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
	if len(w) == 0 {
		return "", a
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
	rows, err := s.db.Query(s.q("SELECT id,content,kind,host,os,source,pinned,created_at FROM entries"+w+" ORDER BY created_at DESC, id DESC LIMIT ? OFFSET ?"), args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []Entry{}
	for rows.Next() {
		var e Entry
		var p int
		if err := rows.Scan(&e.ID, &e.Text, &e.Kind, &e.Host, &e.OS, &e.Source, &p, &e.CreatedAt); err != nil {
			return nil, 0, err
		}
		e.Pinned = p == 1
		out = append(out, e)
	}
	return out, total, rows.Err()
}

func (s *Store) Delete(id int64) error {
	_, err := s.db.Exec(s.q("DELETE FROM entries WHERE id = ?"), id)
	return err
}

func (s *Store) SetPinned(id int64, pinned bool) error {
	p := 0
	if pinned {
		p = 1
	}
	_, err := s.db.Exec(s.q("UPDATE entries SET pinned = ? WHERE id = ?"), p, id)
	return err
}

func (s *Store) Stats() (Stats, error) {
	st := Stats{Sources: map[string]int64{}, Hosts: map[string]int64{}}
	now := time.Now()
	midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	if err := s.db.QueryRow(`SELECT COUNT(*), COALESCE(SUM(LENGTH(content)),0), COALESCE(SUM(pinned),0) FROM entries`).Scan(&st.Total, &st.Bytes, &st.Pinned); err != nil {
		return st, err
	}
	if err := s.db.QueryRow(s.q(`SELECT COUNT(*) FROM entries WHERE created_at >= ?`), midnight.Unix()).Scan(&st.Today); err != nil {
		return st, err
	}
	for col, dst := range map[string]map[string]int64{"source": st.Sources, "host": st.Hosts} {
		rows, err := s.db.Query(fmt.Sprintf(`SELECT %s, COUNT(*) FROM entries GROUP BY %s ORDER BY COUNT(*) DESC LIMIT 10`, col, col))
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
	rows, err := s.db.Query(s.q(`SELECT created_at FROM entries WHERE created_at >= ?`), start.Unix())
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

// Prune applies retention. Pinned entries are never removed.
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
		err := s.db.QueryRow(s.q("SELECT id FROM entries WHERE pinned = 0 ORDER BY id DESC LIMIT 1 OFFSET ?"), max).Scan(&edge)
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
