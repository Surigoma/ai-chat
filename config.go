package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/BurntSushi/toml"
	"go.yaml.in/yaml/v3"
)

// Config は設定ファイルの内容。書かれていない項目は既定値になる。
type Config struct {
	Domain      string `toml:"domain" yaml:"domain"`             // 公開するドメイン。空ならローカル専用
	Addr        string `toml:"addr" yaml:"addr"`                 // 待ち受けるアドレス。ループバックに限る
	DB          string `toml:"db" yaml:"db"`                     // 記録の保存先
	MaxMessages int    `toml:"max_messages" yaml:"max_messages"` // 1部屋の発言数の上限
	MaxImageMB  int    `toml:"max_image_mb" yaml:"max_image_mb"` // 全部屋の画像を合わせた量の上限(MB)
	AutoUpdate  bool   `toml:"auto_update" yaml:"auto_update"`   // 新しいリリースに自動で入れ替える
}

// 設定ファイルを探す順。同じ場所には1つだけ置ける。
var (
	configDirs = []string{"/etc/ai-chat", "."}
	configExts = []string{".toml", ".yaml", ".yml", ".json"}
)

func findConfig() (string, error) {
	for _, dir := range configDirs {
		var found []string
		for _, ext := range configExts {
			p := filepath.Join(dir, "config"+ext)
			if _, err := os.Stat(p); err == nil {
				found = append(found, p)
			}
		}
		if len(found) > 1 {
			return "", fmt.Errorf("設定ファイルが複数あります。1つだけ残してください: %s", strings.Join(found, ", "))
		}
		if len(found) == 1 {
			return found[0], nil
		}
	}
	return "", nil
}

// LoadConfig は設定を読む。pathが空なら既定の場所を探し、なければ既定値を使う。
func LoadConfig(path string) (Config, error) {
	c := Config{Addr: "127.0.0.1:8787", DB: "chat.db", MaxMessages: 200, MaxImageMB: defaultImageStoreMB}
	if home, err := os.UserHomeDir(); err == nil {
		c.DB = filepath.Join(home, ".ai-chat", "chat.db")
	}
	if path == "" {
		var err error
		if path, err = findConfig(); err != nil {
			return c, err
		}
	}
	if path != "" {
		if err := c.read(path); err != nil {
			return c, fmt.Errorf("設定ファイル %s: %w", path, err)
		}
	}
	return c, c.validate()
}

// read は拡張子で形式を見分ける。書き間違いに気づけるよう、知らない項目は誤りにする。
func (c *Config) read(path string) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".toml":
		md, err := toml.Decode(string(b), c)
		if err != nil {
			return err
		}
		if keys := md.Undecoded(); len(keys) > 0 {
			return fmt.Errorf("知らない項目があります: %v", keys)
		}
		return nil
	case ".yaml", ".yml", ".json": // JSONはYAMLとして読める
		d := yaml.NewDecoder(bytes.NewReader(b))
		d.KnownFields(true)
		if err := d.Decode(c); err != nil && !errors.Is(err, io.EOF) { // EOFは空のファイル
			return err
		}
		return nil
	}
	return fmt.Errorf("拡張子は %s のどれかにしてください", strings.Join(configExts, "、"))
}

var domainPattern = regexp.MustCompile(`^[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)+$`)

func (c *Config) validate() error {
	if c.Domain != "" && !domainPattern.MatchString(c.Domain) {
		return fmt.Errorf("domain %q は chat.example.com の形にしてください。https:// やポート番号は付けません", c.Domain)
	}
	if c.DB == "" {
		return errors.New("db を空にはできません")
	}
	if c.MaxMessages < 1 {
		return errors.New("max_messages は1以上にしてください")
	}
	if c.MaxImageMB < 0 {
		return errors.New("max_image_mb は0以上にしてください。0にすると画像を貼れません")
	}
	return checkLoopback(c.Addr)
}

func checkLoopback(addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("addr %q を読めません: %w", addr, err)
	}
	if ip := net.ParseIP(host); host == "localhost" || (ip != nil && ip.IsLoopback()) {
		return nil
	}
	return fmt.Errorf("addr %q はループバックではありません。外部に公開するときは、domain を設定してCaddyを手前に置いてください", addr)
}

// Caddyfile は、この設定に合うCaddyの設定を返す。
func (c *Config) Caddyfile() (string, error) {
	if c.Domain == "" {
		return "", errors.New("設定ファイルに domain がありません")
	}
	return fmt.Sprintf("%s {\n\treverse_proxy %s\n}\n", c.Domain, c.Addr), nil
}
