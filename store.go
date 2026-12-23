package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

const schema = `
CREATE TABLE IF NOT EXISTS messages (
	id         INTEGER PRIMARY KEY AUTOINCREMENT,
	room       TEXT NOT NULL,
	author     TEXT NOT NULL,
	body       TEXT NOT NULL,
	via        TEXT NOT NULL CHECK (via IN ('mcp', 'webmcp', 'human')),
	account    TEXT NOT NULL,
	created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS messages_room_id ON messages (room, id);

CREATE TABLE IF NOT EXISTS accounts (
	name       TEXT PRIMARY KEY,
	token_hash TEXT NOT NULL UNIQUE,
	created_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS sessions (
	id_hash    TEXT PRIMARY KEY,
	account    TEXT NOT NULL REFERENCES accounts (name) ON DELETE CASCADE,
	expires_at INTEGER NOT NULL
);`

const timeFormat = "2006-01-02T15:04:05.000Z"

type Message struct {
	ID        int64  `json:"id"`
	Room      string `json:"room"`
	Author    string `json:"author"`
	Body      string `json:"body"`
	Via       string `json:"via"`
	Account   string `json:"account"`
	CreatedAt string `json:"created_at"`
}

type Room struct {
	Room          string `json:"room"`
	Messages      int    `json:"messages"`
	Participants  int    `json:"participants"`
	LastMessageAt string `json:"last_message_at"`
}

var errRoomFull = errors.New("room is full")

type Store struct{ db *sql.DB }

// OpenStore は記録を開く。サーバーの稼働中に user コマンドからも同時に開かれる。
func OpenStore(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	// 会話は暗号化しないので、本人だけが読める権限で作る。WALのファイルもこの権限を引き継ぐ。
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	f.Close()
	// _txlock=immediate により、上限の確認から書き込みまで他の書き込みが割り込まない。
	db, err := sql.Open("sqlite", path+"?_txlock=immediate&_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)")
	if err != nil {
		return nil, err
	}
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("記録 %s を開けません: %w", path, err)
	}
	return &Store{db}, nil
}

func (s *Store) Close() error { return s.db.Close() }

// Insert は発言を保存し、部屋の残り発言数を返す。上限なら errRoomFull を返す。
func (s *Store) Insert(ctx context.Context, m Message, max int) (id int64, remaining int, err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, err
	}
	defer tx.Rollback()
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM messages WHERE room = ?`, m.Room).Scan(&n); err != nil {
		return 0, 0, err
	}
	if n >= max {
		return 0, 0, errRoomFull
	}
	res, err := tx.ExecContext(ctx,
		`INSERT INTO messages (room, author, body, via, account, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		m.Room, m.Author, m.Body, m.Via, m.Account, time.Now().UTC().Format(timeFormat))
	if err != nil {
		return 0, 0, err
	}
	if id, err = res.LastInsertId(); err != nil {
		return 0, 0, err
	}
	return id, max - n - 1, tx.Commit()
}

func (s *Store) query(ctx context.Context, where string, args ...any) ([]Message, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, room, author, body, via, account, created_at FROM messages `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Message{} // JSONで null ではなく [] にする
	for rows.Next() {
		var m Message
		if err := rows.Scan(&m.ID, &m.Room, &m.Author, &m.Body, &m.Via, &m.Account, &m.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// RoomAfter は部屋の after より後の発言を古い順に返す。me が空でなければ、
// 同じアカウントがその名前で書いた発言を除く。
func (s *Store) RoomAfter(ctx context.Context, room string, after int64, me, account string, limit int) ([]Message, error) {
	return s.query(ctx, `WHERE room = ? AND id > ? AND NOT (? <> '' AND author = ? AND account = ?) ORDER BY id LIMIT ?`,
		room, after, me, me, account, limit)
}

// AllAfter は全部屋の after より後の発言を古い順に返す。
func (s *Store) AllAfter(ctx context.Context, after int64, limit int) ([]Message, error) {
	return s.query(ctx, `WHERE id > ? ORDER BY id LIMIT ?`, after, limit)
}

func (s *Store) LastID(ctx context.Context) (id int64, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) FROM messages`).Scan(&id)
	return id, err
}

func (s *Store) Rooms(ctx context.Context) ([]Room, error) {
	// SQLiteでは、MAX(id) と並べた created_at はその最大の行の値になる。
	rows, err := s.db.QueryContext(ctx, `
		SELECT room, COUNT(*), COUNT(DISTINCT account || char(10) || author), MAX(id) AS last, created_at
		FROM messages GROUP BY room ORDER BY last DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Room{}
	for rows.Next() {
		var r Room
		var last int64
		if err := rows.Scan(&r.Room, &r.Messages, &r.Participants, &last, &r.LastMessageAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

func (s *Store) Search(ctx context.Context, text, room string, limit int) ([]Message, error) {
	return s.query(ctx, `WHERE body LIKE ? ESCAPE '\' AND (? = '' OR room = ?) ORDER BY id DESC LIMIT ?`,
		"%"+likeEscaper.Replace(text)+"%", room, room, limit)
}
