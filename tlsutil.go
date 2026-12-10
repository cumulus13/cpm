package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func certFingerprint(der []byte) string {
	h := sha256.Sum256(der)
	return hex.EncodeToString(h[:])
}

func normFingerprint(s string) string {
	return strings.ToLower(strings.NewReplacer(":", "", " ", "", "-", "").Replace(s))
}

// clientTLS builds the TLS settings used to reach a remote cpm server: system roots,
// optionally plus a CA file, or replaced by certificate pinning (self-signed servers).
func clientTLS(cfg *Config) (*tls.Config, error) {
	tc := &tls.Config{MinVersion: tls.VersionTLS12}
	if p := cfg.Remote.CAFile; p != "" {
		pemData, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		pool, err := x509.SystemCertPool()
		if err != nil || pool == nil {
			pool = x509.NewCertPool()
		}
		if !pool.AppendCertsFromPEM(pemData) {
			return nil, fmt.Errorf("%s: no certificate found", p)
		}
		tc.RootCAs = pool
	}
	if fp := normFingerprint(cfg.Remote.Fingerprint); fp != "" {
		tc.InsecureSkipVerify = true // replaced by the exact-certificate pin below
		tc.VerifyPeerCertificate = func(raw [][]byte, _ [][]*x509.Certificate) error {
			if len(raw) == 0 {
				return errors.New("server presented no certificate")
			}
			if got := certFingerprint(raw[0]); got != fp {
				return fmt.Errorf("server certificate fingerprint mismatch (got %s)", got)
			}
			return nil
		}
	}
	return tc, nil
}

// generateSelfSigned writes an ECDSA P-256 certificate valid for hosts (DNS names or IPs).
func generateSelfSigned(hosts []string, days int, certPath, keyPath string) (string, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return "", err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 126))
	if err != nil {
		return "", err
	}
	tpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "cpm"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().AddDate(0, 0, days),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	for _, h := range hosts {
		if ip := net.ParseIP(h); ip != nil {
			tpl.IPAddresses = append(tpl.IPAddresses, ip)
		} else if h != "" {
			tpl.DNSNames = append(tpl.DNSNames, h)
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		return "", err
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(certPath), 0o700); err != nil {
		return "", err
	}
	if err := os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644); err != nil {
		return "", err
	}
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		return "", err
	}
	return certFingerprint(der), nil
}

func pemFingerprint(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	blk, _ := pem.Decode(b)
	if blk == nil || blk.Type != "CERTIFICATE" {
		return "", fmt.Errorf("%s: no certificate", path)
	}
	return certFingerprint(blk.Bytes), nil
}

// checkListenSafety refuses to serve tokens and clipboard data in clear text on a network interface.
func checkListenSafety(cfg *Config, listen string) error {
	if cfg.Server.TLSCert != "" && cfg.Server.TLSKey != "" {
		return nil
	}
	host, _, err := net.SplitHostPort(listen)
	if err != nil {
		return err
	}
	if host == "localhost" {
		return nil
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return nil
	}
	if cfg.Server.AllowPlainHTTP {
		return nil
	}
	return fmt.Errorf("refusing to listen on %s without TLS: run `cpm tls init` (or set server.tls_cert/tls_key), "+
		"or set server.allow_plain_http=true if a reverse proxy terminates TLS", listen)
}

func cmdTLS(ui *UI, cfg *Config, args []string) int {
	usage := "usage: cpm tls init [--host a,b,c] [--days N] | cpm tls fingerprint [CERT.pem]"
	if len(args) == 0 {
		fmt.Println(usage)
		return 2
	}
	switch args[0] {
	case "init":
		hosts := []string{"localhost", "127.0.0.1", "::1"}
		if h, _ := os.Hostname(); h != "" {
			hosts = append(hosts, h)
		}
		days := 3650
		for i := 1; i < len(args); i++ {
			switch {
			case args[i] == "--host" && i+1 < len(args):
				i++
				hosts = append(hosts, strings.Split(args[i], ",")...)
			case args[i] == "--days" && i+1 < len(args):
				i++
				n, err := strconv.Atoi(args[i])
				if err != nil || n < 1 {
					fmt.Println(usage)
					return 2
				}
				days = n
			default:
				fmt.Println(usage)
				return 2
			}
		}
		dir := filepath.Join(ConfigDir(), "tls")
		crt, key := filepath.Join(dir, "server.crt"), filepath.Join(dir, "server.key")
		fp, err := generateSelfSigned(hosts, days, crt, key)
		if err != nil {
			fmt.Fprintln(os.Stderr, ui.bad("error:"), err)
			return 1
		}
		cfg.Server.TLSCert, cfg.Server.TLSKey = crt, key
		if err := cfg.Save(); err != nil {
			fmt.Fprintln(os.Stderr, ui.bad("error:"), err)
			return 1
		}
		fmt.Printf("%s wrote %s and %s (server.tls_cert/tls_key set)\n", ui.ok(ui.icon("🔒", "+")), crt, key)
		fmt.Println("certificate valid for:", strings.Join(hosts, ", "))
		fmt.Println("sha256 fingerprint:   ", ui.hi(fp))
		fmt.Println("On each client device:  cpm config set remote.url https://HOST:PORT")
		fmt.Println("                        cpm config set remote.tls_fingerprint", fp)
	case "fingerprint":
		p := cfg.Server.TLSCert
		if len(args) > 1 {
			p = args[1]
		}
		fp, err := pemFingerprint(p)
		if err != nil {
			fmt.Fprintln(os.Stderr, ui.bad("error:"), err)
			return 1
		}
		fmt.Println(fp)
	default:
		fmt.Println(usage)
		return 2
	}
	return 0
}
