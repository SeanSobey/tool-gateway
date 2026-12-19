package config

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// testCA writes a self-signed CA certificate as PEM into dir.
func testCA(t *testing.T, dir string) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Invented Test CA"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "ca.pem")
	if err := os.WriteFile(p, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// exportConfig is a config.yaml with an export block; envDir is listed
// under credentials.env_file_dirs.
func exportConfig(envDir, block string) string {
	return "schema: tg-config/v0\npacks_dir: packs\ncredentials:\n  env_file_dirs: [\"" + filepath.ToSlash(envDir) + "\"]\nexport:\n  otlp:\n" + block
}

// TestExportConfig: export.otlp's endpoint must be https, or http to a
// loopback address; every header comes from a credential reference (an env
// file in an allowed folder and a variable), never a value; ca_file must be
// a readable PEM certificate file; the bounds hold; every message names its
// field.
func TestExportConfig(t *testing.T) {
	dir := t.TempDir()
	envDir := filepath.Join(dir, "envs")
	if err := os.MkdirAll(envDir, 0o700); err != nil {
		t.Fatal(err)
	}
	envFile := filepath.ToSlash(filepath.Join(envDir, "otlp.env"))
	ca := filepath.ToSlash(testCA(t, dir))
	notPEM := filepath.Join(dir, "not.pem")
	if err := os.WriteFile(notPEM, []byte("not a certificate\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "config.yaml")

	good := map[string]string{
		"https with everything": "    endpoint: https://collector.example.test/v1/logs\n    headers:\n      Authorization: {env_file: \"" + envFile + "\", variable: OTLP_TOKEN}\n" +
			"      X-Scope-OrgID: {env_file: \"" + envFile + "\", variable: OTLP_TENANT}\n    ca_file: \"" + ca + "\"\n    timeout: 5s\n    batch_size: 250\n    interval: 30s\n    deployment_environment: dev\n",
		"loki path and port": "    endpoint: https://loki.example.test:3100/otlp/v1/logs\n",
		"http to 127.0.0.1":  "    endpoint: http://127.0.0.1:4318/v1/logs\n",
		"http to ::1":        "    endpoint: http://[::1]:4318/v1/logs\n",
		"http to 127.0.0.53": "    endpoint: http://127.0.0.53/v1/logs\n",
	}
	for name, block := range good {
		c, err := Parse(path, []byte(exportConfig(envDir, block)))
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		o := c.Export.OTLP
		if o == nil || o.URL == nil || o.Batch < 1 || o.Wait < time.Second || o.Every < time.Second {
			t.Errorf("%s: not resolved: %+v", name, o)
		}
	}
	c, err := Parse(path, []byte(exportConfig(envDir, good["https with everything"])))
	if err != nil {
		t.Fatal(err)
	}
	o := c.Export.OTLP
	if o.Wait != 5*time.Second || o.Every != 30*time.Second || o.Batch != 250 || len(o.CAPEM) == 0 || o.URL.Path != "/v1/logs" ||
		o.Headers["Authorization"].Path == "" || strings.Join(o.HeaderNames(), ",") != "Authorization,X-Scope-OrgID" {
		t.Errorf("resolved: %+v", o)
	}
	c, err = Parse(path, []byte(exportConfig(envDir, good["http to 127.0.0.1"])))
	if err != nil {
		t.Fatal(err)
	}
	if o := c.Export.OTLP; o.Wait != DefaultExportTimeout || o.Every != DefaultExportInterval || o.Batch != DefaultExportBatchSize {
		t.Errorf("defaults: %+v", o)
	}
	if c, err := Parse(path, []byte(sample)); err != nil || c.Export.OTLP != nil {
		t.Errorf("no export block: %+v %v", c, err)
	}

	bad := map[string]struct{ block, field, says string }{
		"no endpoint":           {"    batch_size: 10\n", "export.otlp.endpoint", "is required"},
		"http to a host":        {"    endpoint: http://collector.example.test/v1/logs\n", "export.otlp.endpoint", "loopback"},
		"http to localhost":     {"    endpoint: http://localhost:4318/v1/logs\n", "export.otlp.endpoint", "loopback"},
		"http to a LAN address": {"    endpoint: http://10.0.0.5:4318/v1/logs\n", "export.otlp.endpoint", "loopback"},
		"another scheme":        {"    endpoint: grpc://collector.example.test:4317/v1/logs\n", "export.otlp.endpoint", "https://"},
		"user and password":     {"    endpoint: https://reader:hunter2-otlp@collector.example.test/v1/logs\n", "export.otlp.endpoint", "user name or password"},
		"no path":               {"    endpoint: https://collector.example.test\n", "export.otlp.endpoint", "no path"},
		"a query":               {"    endpoint: https://collector.example.test/v1/logs?token=abc\n", "export.otlp.endpoint", "query"},
		"a fragment":            {"    endpoint: https://collector.example.test/v1/logs#x\n", "export.otlp.endpoint", "fragment"},
		"a space":               {"    endpoint: \"https://collector.example.test/v1/logs x\"\n", "export.otlp.endpoint", "white space"},
		"a bad port":            {"    endpoint: https://collector.example.test:99999/v1/logs\n", "export.otlp.endpoint", "port"},
		"header without reference": {"    endpoint: https://collector.example.test/v1/logs\n    headers:\n      Authorization: {}\n",
			"export.otlp.headers.Authorization", "no credential reference"},
		"header with no env file": {"    endpoint: https://collector.example.test/v1/logs\n    headers:\n      Authorization: {variable: OTLP_TOKEN}\n",
			"export.otlp.headers.Authorization.env_file", "is required"},
		"header with no variable": {"    endpoint: https://collector.example.test/v1/logs\n    headers:\n      Authorization: {env_file: \"" + envFile + "\"}\n",
			"export.otlp.headers.Authorization.variable", "not a variable name"},
		"header env file outside": {"    endpoint: https://collector.example.test/v1/logs\n    headers:\n      Authorization: {env_file: \"" + filepath.ToSlash(filepath.Join(dir, "elsewhere.env")) + "\", variable: OTLP_TOKEN}\n",
			"export.otlp.headers.Authorization.env_file", "not inside"},
		"header env file relative": {"    endpoint: https://collector.example.test/v1/logs\n    headers:\n      Authorization: {env_file: otlp.env, variable: OTLP_TOKEN}\n",
			"export.otlp.headers.Authorization.env_file", "absolute"},
		"header named like the exporter's": {"    endpoint: https://collector.example.test/v1/logs\n    headers:\n      Content-Type: {env_file: \"" + envFile + "\", variable: OTLP_TOKEN}\n",
			"export.otlp.headers.Content-Type", "set by the exporter"},
		"header name with a space": {"    endpoint: https://collector.example.test/v1/logs\n    headers:\n      \"Bad Name\": {env_file: \"" + envFile + "\", variable: OTLP_TOKEN}\n",
			"export.otlp.headers", "not an HTTP header name"},
		"header value in the file": {"    endpoint: https://collector.example.test/v1/logs\n    headers:\n      Authorization: \"Bearer " + "otlp-cfg-1b2c3d4e5f60\"\n",
			"", "never written in config.yaml"},
		"header value short": {"    endpoint: https://collector.example.test/v1/logs\n    headers:\n      Authorization: hunter2-otlp\n",
			"", "never written in config.yaml"},
		"header reference with an unknown field": {"    endpoint: https://collector.example.test/v1/logs\n    headers:\n      Authorization: {env_file: \"" + envFile + "\", variable: OTLP_TOKEN, value: hunter2-otlp}\n",
			"", "env_file and variable only"},
		"CA file missing":   {"    endpoint: https://collector.example.test/v1/logs\n    ca_file: \"" + filepath.ToSlash(filepath.Join(dir, "missing.pem")) + "\"\n", "export.otlp.ca_file", "cannot be read"},
		"CA file not PEM":   {"    endpoint: https://collector.example.test/v1/logs\n    ca_file: \"" + filepath.ToSlash(notPEM) + "\"\n", "export.otlp.ca_file", "no PEM certificate"},
		"CA file relative":  {"    endpoint: https://collector.example.test/v1/logs\n    ca_file: ca.pem\n", "export.otlp.ca_file", "absolute"},
		"CA file with http": {"    endpoint: http://127.0.0.1:4318/v1/logs\n    ca_file: \"" + ca + "\"\n", "export.otlp.ca_file", "only with an https"},
		"timeout too short": {"    endpoint: https://collector.example.test/v1/logs\n    timeout: 10ms\n", "export.otlp.timeout", "from 1s to 2m"},
		"interval too long": {"    endpoint: https://collector.example.test/v1/logs\n    interval: 2h\n", "export.otlp.interval", "from 1s to 1h"},
		"batch too big":     {"    endpoint: https://collector.example.test/v1/logs\n    batch_size: 5000\n", "export.otlp.batch_size", "from 1 to 1000"},
		"batch negative":    {"    endpoint: https://collector.example.test/v1/logs\n    batch_size: -1\n", "export.otlp.batch_size", "from 1 to 1000"},
		"bad environment":   {"    endpoint: https://collector.example.test/v1/logs\n    deployment_environment: \"prod env\"\n", "export.otlp.deployment_environment", "letters"},
		"unknown field":     {"    endpoint: https://collector.example.test/v1/logs\n    insecure: true\n", "", "insecure"},
	}
	for name, b := range bad {
		_, err := Parse(path, []byte(exportConfig(envDir, b.block)))
		if err == nil {
			t.Errorf("%s: accepted", name)
			continue
		}
		msg := err.Error()
		if !strings.Contains(msg, b.field) || !strings.Contains(msg, b.says) {
			t.Errorf("%s: the message does not name %q and say %q: %s", name, b.field, b.says, msg)
		}
		for _, secret := range []string{"hunter2-otlp", "otlp-cfg-1b2c3d4e5f60"} {
			if strings.Contains(msg, secret) {
				t.Errorf("%s: the message quotes a secret: %s", name, msg)
			}
		}
	}
}
