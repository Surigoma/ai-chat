package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeConfig(t *testing.T, name, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadConfigFormats(t *testing.T) {
	want := Config{Domain: "chat.example.com", Addr: "127.0.0.1:9000", DB: "/x/chat.db", MaxMessages: 50, MaxImageMB: 5, AutoUpdate: true}
	yaml := "domain: chat.example.com\naddr: 127.0.0.1:9000\ndb: /x/chat.db\nmax_messages: 50\nauto_update: true\nmax_image_mb: 5\n"
	for name, body := range map[string]string{
		"c.toml": "domain = 'chat.example.com'\naddr = '127.0.0.1:9000'\ndb = '/x/chat.db'\nmax_messages = 50\nauto_update = true\nmax_image_mb = 5\n",
		"c.yaml": yaml,
		"c.yml":  yaml,
		"c.json": `{"domain":"chat.example.com","addr":"127.0.0.1:9000","db":"/x/chat.db","max_messages":50,"max_image_mb":5,"auto_update":true}`,
	} {
		if got, err := LoadConfig(writeConfig(t, name, body)); err != nil || got != want {
			t.Errorf("%s: %+v %v", name, got, err)
		}
	}
	for _, name := range []string{"empty.toml", "empty.yaml"} {
		if got, err := LoadConfig(writeConfig(t, name, "")); err != nil || got.Addr != "127.0.0.1:8787" || got.MaxMessages != 200 {
			t.Errorf("%s: 既定値になるはず: %+v %v", name, got, err)
		}
	}
}

func TestLoadConfigErrors(t *testing.T) {
	for _, c := range [][2]string{
		{"typo.toml", "domein = 'a.example'"},
		{"typo.yaml", "domein: a.example"},
		{"url.yaml", "domain: https://a.example"},
		{"port.yaml", "domain: a.example:443"},
		{"open.toml", "addr = '0.0.0.0:8787'"},
		{"max.yaml", "max_messages: 0"},
		{"image.yaml", "max_image_mb: -1"},
		{"c.ini", "domain=a.example"},
	} {
		if _, err := LoadConfig(writeConfig(t, c[0], c[1])); err == nil {
			t.Errorf("%s は誤りになるはず", c[0])
		}
	}
	if _, err := LoadConfig(filepath.Join(t.TempDir(), "none.toml")); err == nil {
		t.Error("指定したファイルがなければ誤りになるはず")
	}
}

func TestFindConfig(t *testing.T) {
	old := configDirs
	t.Cleanup(func() { configDirs = old })
	first, second := t.TempDir(), t.TempDir()
	configDirs = []string{first, second}
	if p, err := findConfig(); p != "" || err != nil {
		t.Errorf("なければ空: %q %v", p, err)
	}
	put := func(dir, name string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	put(second, "config.toml")
	want := put(first, "config.yaml")
	if p, err := findConfig(); p != want || err != nil {
		t.Errorf("先の場所を優先するはず: %q %v", p, err)
	}
	put(first, "config.toml")
	if _, err := findConfig(); err == nil || !strings.Contains(err.Error(), "複数") {
		t.Errorf("複数あれば誤りになるはず: %v", err)
	}
}

func TestCaddyfile(t *testing.T) {
	c := Config{Domain: "chat.example.com", Addr: "127.0.0.1:9000"}
	if s, err := c.Caddyfile(); err != nil || s != "chat.example.com {\n\treverse_proxy 127.0.0.1:9000\n}\n" {
		t.Errorf("%q %v", s, err)
	}
	if _, err := (&Config{}).Caddyfile(); err == nil {
		t.Error("domainがなければ誤りになるはず")
	}
}
