package main

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestConfiguration(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	write := func(name string, data []byte) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	good := write("good.pem", pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))
	bad := write("bad.pem", []byte("KEYSECRET not a key"))

	env := map[string]string{
		"DP_GITHUB_URL":          "https://github.com/o/r",
		"DP_APP_CLIENT_ID":       "Iv1.x",
		"DP_APP_INSTALLATION_ID": "42",
		"DP_APP_KEY_FILE":        good,
		"DP_SCALE_SET":           "dirty-pages",
	}
	cfg, err := loadConfig(func(k string) string { return env[k] })
	if err != nil {
		t.Fatal(err)
	}
	if _, err := newClient(cfg); err != nil {
		t.Fatal(err)
	}

	for _, c := range []struct{ key, value string }{
		{"DP_GITHUB_URL", ""},
		{"DP_GITHUB_URL", "github.com/o/r"},
		{"DP_GITHUB_URL", "https://github.com"},
		{"DP_GITHUB_URL", "https://KEYSECRET@github.com/o/r"},
		{"DP_APP_CLIENT_ID", ""},
		{"DP_APP_INSTALLATION_ID", "x"},
		{"DP_APP_INSTALLATION_ID", "0"},
		{"DP_APP_KEY_FILE", filepath.Join(dir, "KEYSECRET")},
		{"DP_APP_KEY_FILE", bad},
		{"DP_SCALE_SET", " "},
	} {
		var stdout, stderr bytes.Buffer
		code := start(func(k string) string {
			if k == c.key {
				return c.value
			}
			return env[k]
		}, strings.NewReader(""), &stdout, &stderr)
		if code != 2 || stdout.Len() != 0 || stderr.Len() == 0 || strings.Contains(stderr.String(), "KEYSECRET") {
			t.Errorf("%s=%q: code %d, stderr %s", c.key, c.value, code, &stderr)
		}
	}
}
