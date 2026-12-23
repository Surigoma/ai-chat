package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
)

// 認証は参加者ごとのトークンで行う。トークンは256ビットの乱数なので総当たりは成り立たず、
// 記録にはSHA-256のハッシュだけを残す。画面はトークンを一度だけ受け取り、
// 以後は別に発行したセッションIDをCookieで使う。

const (
	tokenPrefix     = "aic_"
	sessionLifetime = 30 * 24 * time.Hour
)

var errUnauthorized = errors.New("認証に失敗しました")

func randomSecret() string {
	b := make([]byte, 32)
	rand.Read(b) // 失敗時はGoがプロセスを止めるので、エラーは返らない
	return hex.EncodeToString(b)
}

func hashSecret(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

// AddAccount はアカウントを作り、一度しか見られないトークンを返す。
func (s *Store) AddAccount(ctx context.Context, name string) (string, error) {
	name, err := cleanName("アカウント名", name)
	if err != nil {
		return "", err
	}
	token := tokenPrefix + randomSecret()
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO accounts (name, token_hash, created_at) VALUES (?, ?, ?) ON CONFLICT (name) DO NOTHING`,
		name, hashSecret(token), time.Now().UTC().Format(timeFormat))
	if err != nil {
		return "", err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return "", fmt.Errorf("アカウント %q は既にあります。トークンを作り直すには、先に user remove で消してください", name)
	}
	return token, nil
}

// RemoveAccount はトークンとログイン中のセッションを無効にする。発言は残る。
func (s *Store) RemoveAccount(ctx context.Context, name string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM accounts WHERE name = ?`, strings.TrimSpace(name))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("アカウント %q はありません", name)
	}
	return nil
}

func (s *Store) Accounts(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT name FROM accounts ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

func (s *Store) lookup(ctx context.Context, query string, args ...any) (string, error) {
	var name string
	err := s.db.QueryRowContext(ctx, query, args...).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errUnauthorized
	}
	return name, err
}

func (s *Store) AccountByToken(ctx context.Context, token string) (string, error) {
	return s.lookup(ctx, `SELECT name FROM accounts WHERE token_hash = ?`, hashSecret(token))
}

func (s *Store) AccountBySession(ctx context.Context, id string) (string, error) {
	return s.lookup(ctx, `SELECT account FROM sessions WHERE id_hash = ? AND expires_at > ?`,
		hashSecret(id), time.Now().Unix())
}

func (s *Store) NewSession(ctx context.Context, account string) (string, error) {
	now := time.Now()
	if _, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at <= ?`, now.Unix()); err != nil {
		return "", err
	}
	id := randomSecret()
	_, err := s.db.ExecContext(ctx, `INSERT INTO sessions (id_hash, account, expires_at) VALUES (?, ?, ?)`,
		hashSecret(id), account, now.Add(sessionLifetime).Unix())
	return id, err
}

func (s *Store) EndSession(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE id_hash = ?`, hashSecret(id))
	return err
}
