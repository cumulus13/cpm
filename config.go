package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type Config struct {
	Style   string `json:"style"` // auto | linux | windows
	Color   bool   `json:"color"`
	Emoji   bool   `json:"emoji"`
	History bool   `json:"history"` // record every copy

	DB struct {
		Driver string `json:"driver"` // sqlite | postgres | mysql
		DSN    string `json:"dsn"`    // empty = default sqlite file
	} `json:"db"`

	Server struct {
		Listen  string `json:"listen"`
		TLSCert string `json:"tls_cert"`
		TLSKey  string `json:"tls_key"`
	} `json:"server"`

	Remote struct { // when URL is set, the CLI posts to a cpm server instead of the local DB
		URL   string `json:"url"`
		Token string `json:"token"`
	} `json:"remote"`

	Growl struct {
		Enabled bool   `json:"enabled"`
		Host    string `json:"host"`
		Icon    string `json:"icon"` // PNG path; empty = embedded cpm.png
	} `json:"growl"`

	Monitor struct { // record everything copied on this machine, by any application
		Enabled     bool   `json:"enabled"`
		IntervalMS  int    `json:"interval_ms"`  // poll interval; non-Windows is floored at 1000
		MaxBytes    int    `json:"max_bytes"`    // longer text is skipped (0 = no limit)
		IgnoreRegex string `json:"ignore_regex"` // matching text is never recorded
		Notify      bool   `json:"notify"`       // Growl notification per recorded item
	} `json:"monitor"`

	Retention struct {
		Days       int `json:"days"`        // 0 = keep forever
		MaxEntries int `json:"max_entries"` // 0 = unlimited
	} `json:"retention"`
}

func DefaultConfig() *Config {
	c := &Config{Style: "auto", Color: true, Emoji: true, History: true}
	c.DB.Driver = "sqlite"
	c.Server.Listen = "127.0.0.1:8787"
	c.Growl.Host = "127.0.0.1:23053"
	c.Monitor.IntervalMS = 500
	c.Monitor.MaxBytes = 262144
	c.Retention.Days = 90
	return c
}

func ConfigDir() string {
	if p := os.Getenv("CPM_HOME"); p != "" {
		return p
	}
	d, err := os.UserConfigDir()
	if err != nil {
		h, _ := os.UserHomeDir()
		d = filepath.Join(h, ".config")
	}
	return filepath.Join(d, "cpm")
}

func ConfigPath() string {
	if p := os.Getenv("CPM_CONFIG"); p != "" {
		return p
	}
	return filepath.Join(ConfigDir(), "config.json")
}

func LoadConfig() (*Config, error) {
	c := DefaultConfig()
	b, err := os.ReadFile(ConfigPath())
	if errors.Is(err, os.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, c); err != nil {
		return nil, fmt.Errorf("%s: %w", ConfigPath(), err)
	}
	return c, nil
}

func (c *Config) Save() error {
	p := ConfigPath()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(c, "", "  ")
	return os.WriteFile(p, append(b, '\n'), 0o600)
}

func (c *Config) StyleValue() Style {
	switch strings.ToLower(c.Style) {
	case "linux", "unix", "posix":
		return StyleLinux
	case "windows", "win":
		return StyleWindows
	}
	return StyleNative
}

// SetKey sets a dotted key such as "growl.enabled" from a string value.
func (c *Config) SetKey(key, val string) error {
	b, _ := json.Marshal(c)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	cur := m
	parts := strings.Split(key, ".")
	for i, p := range parts {
		v, ok := cur[p]
		if !ok {
			return fmt.Errorf("unknown key %q", key)
		}
		if i == len(parts)-1 {
			switch v.(type) {
			case bool:
				bv, err := strconv.ParseBool(val)
				if err != nil {
					return fmt.Errorf("%s expects true/false", key)
				}
				cur[p] = bv
			case float64:
				n, err := strconv.Atoi(val)
				if err != nil {
					return fmt.Errorf("%s expects an integer", key)
				}
				cur[p] = n
			case string:
				cur[p] = val
			default:
				return fmt.Errorf("%q is not a leaf key", key)
			}
			break
		}
		sub, ok := v.(map[string]any)
		if !ok {
			return fmt.Errorf("unknown key %q", key)
		}
		cur = sub
	}
	nb, _ := json.Marshal(m)
	return json.Unmarshal(nb, c)
}
