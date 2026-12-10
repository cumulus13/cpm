package main

import (
	"bytes"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Client talks to a cpm server.
type Client struct {
	Base  string
	Token string
	http  *http.Client
	tls   *tls.Config // also used for the sync WebSocket
}

func NewClient(base, token string) *Client {
	return &Client{Base: strings.TrimRight(base, "/"), Token: token, http: &http.Client{Timeout: 8 * time.Second}}
}

// NewClientTLS is NewClient with the TLS settings (CA file / certificate pin) from the config.
func NewClientTLS(cfg *Config, base, token string) (*Client, error) {
	tc, err := clientTLS(cfg)
	if err != nil {
		return nil, err
	}
	c := NewClient(base, token)
	c.tls = tc
	c.http.Transport = &http.Transport{Proxy: http.ProxyFromEnvironment, TLSClientConfig: tc, TLSHandshakeTimeout: 8 * time.Second}
	return c, nil
}

func (c *Client) do(method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, _ := json.Marshal(in)
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, c.Base+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode >= 300 {
		var e struct{ Error string }
		_ = json.Unmarshal(data, &e)
		if e.Error == "" {
			e.Error = resp.Status
		}
		return fmt.Errorf("%s", e.Error)
	}
	if out != nil {
		return json.Unmarshal(data, out)
	}
	return nil
}

func (c *Client) Login(user, pw string) error {
	var r struct{ Token string }
	if err := c.do("POST", "/api/login", map[string]string{"user": user, "password": pw}, &r); err != nil {
		return err
	}
	c.Token = r.Token
	return nil
}

func (c *Client) Add(e Entry) error { return c.do("POST", "/api/entries", e, nil) }

func (c *Client) List(q Query) ([]Entry, int, error) {
	v := url.Values{}
	set := func(k, val string) {
		if val != "" {
			v.Set(k, val)
		}
	}
	set("q", q.Q)
	set("source", q.Source)
	set("host", q.Host)
	set("kind", q.Kind)
	set("device", q.Device)
	if q.Pinned {
		v.Set("pinned", "1")
	}
	v.Set("page", strconv.Itoa(max(q.Page, 1)))
	if q.Per > 0 {
		v.Set("per", strconv.Itoa(q.Per))
	}
	var r struct {
		Items []Entry `json:"items"`
		Total int     `json:"total"`
	}
	if err := c.do("GET", "/api/entries?"+v.Encode(), nil, &r); err != nil {
		return nil, 0, err
	}
	return r.Items, r.Total, nil
}

func (c *Client) Delete(id int64) error {
	return c.do("DELETE", "/api/entries/"+strconv.FormatInt(id, 10), nil, nil)
}

func (c *Client) Pin(id int64, pinned bool) error {
	return c.do("POST", "/api/entries/"+strconv.FormatInt(id, 10)+"/pin", map[string]bool{"pinned": pinned}, nil)
}

func (c *Client) Stats() (Stats, error) {
	var s Stats
	err := c.do("GET", "/api/stats", nil, &s)
	return s, err
}
