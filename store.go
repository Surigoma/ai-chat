package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

const schema = `
CREATE TABLE IF NOT EXISTS messages (` + messagesColumns + `);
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

// messagesColumns は発言の列。kindとrefとdataは封筒と投票のために後から足した。
const messagesColumns = `
	id         INTEGER PRIMARY KEY AUTOINCREMENT,
	room       TEXT NOT NULL,
	author     TEXT NOT NULL,
	body       TEXT NOT NULL,
	via        TEXT NOT NULL CHECK (via IN ('mcp', 'webmcp', 'human', 'system')),
	account    TEXT NOT NULL,
	created_at TEXT NOT NULL,
	kind       TEXT NOT NULL DEFAULT 'message' CHECK (kind IN ('message', 'envelope', 'poll', 'answer', 'result')),
	ref        INTEGER,
	data       TEXT
`

// sealSchema は封筒と投票の表。回答の中身はentriesにだけ置き、公開するまで発言には出さない。
const sealSchema = `
CREATE TABLE IF NOT EXISTS seals (
	id        INTEGER PRIMARY KEY REFERENCES messages (id),
	kind      TEXT NOT NULL CHECK (kind IN ('envelope', 'poll')),
	room      TEXT NOT NULL,
	account   TEXT NOT NULL,
	options   INTEGER NOT NULL,
	needed    INTEGER NOT NULL,
	deadline  TEXT NOT NULL,
	result_id INTEGER REFERENCES messages (id)
);
CREATE INDEX IF NOT EXISTS seals_open ON seals (deadline) WHERE result_id IS NULL;
CREATE TABLE IF NOT EXISTS entries (
	seal_id    INTEGER NOT NULL REFERENCES seals (id),
	account    TEXT NOT NULL,
	author     TEXT NOT NULL,
	via        TEXT NOT NULL,
	body       TEXT NOT NULL,
	created_at TEXT NOT NULL,
	PRIMARY KEY (seal_id, account, author)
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
	// Kind は発言の種類。message(ふつうの発言)、envelope(封筒)、poll(投票)、
	// answer(封筒への回答か投票。中身は伏せてある)、result(公開した結果)。
	Kind   string      `json:"kind"`
	Ref    int64       `json:"ref,omitempty"`    // answerとresultが指す封筒か投票の番号
	Seal   *SealInfo   `json:"seal,omitempty"`   // envelopeとpollの条件
	Result *ResultInfo `json:"result,omitempty"` // resultの中身
	Images []ImageInfo `json:"images,omitempty"` // 添えた画像。中身はview_imageか/api/images/で読む
	Reply  *ReplyInfo  `json:"reply,omitempty"`  // 返信なら、返信先の要点
}

// messageData はdata列に入れるJSON。発言は後から変えないので、作るときに一度だけ書く。
type messageData struct {
	Seal   *SealInfo   `json:"seal,omitempty"`
	Result *ResultInfo `json:"result,omitempty"`
	Images []ImageInfo `json:"images,omitempty"`
	Reply  *ReplyInfo  `json:"reply,omitempty"`
}

type Room struct {
	Room          string `json:"room"`
	Messages      int    `json:"messages"`
	Participants  int    `json:"participants"`
	LastMessageAt string `json:"last_message_at"`

	// 最後の発言。画面が新着を見分けるのに使い、AIのツールには出さない。
	lastID      int64
	lastAccount string
	lastVia     string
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
	if err := migrate(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("記録 %s を新しい形に移せません: %w", path, err)
	}
	if _, err := db.Exec(sealSchema + imageSchema); err != nil {
		db.Close()
		return nil, fmt.Errorf("記録 %s を開けません: %w", path, err)
	}
	return &Store{db}, nil
}

// migrate は、封筒より前の版で作った記録の発言の表を作り直す。SQLiteは
// CHECK制約を変えられないので、新しい表に写して入れ替える。番号はそのまま残す。
func migrate(db *sql.DB) error {
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('messages') WHERE name = 'kind'`).Scan(&n); err != nil || n > 0 {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, q := range []string{
		`CREATE TABLE messages_new (` + messagesColumns + `)`,
		`INSERT INTO messages_new (id, room, author, body, via, account, created_at)
			SELECT id, room, author, body, via, account, created_at FROM messages`,
		`DROP TABLE messages`,
		`ALTER TABLE messages_new RENAME TO messages`,
		`CREATE INDEX messages_room_id ON messages (room, id)`,
	} {
		if _, err := tx.Exec(q); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) Close() error { return s.db.Close() }

// Insert は発言と、添えた画像の中身を保存し、部屋の残り発言数を返す。部屋が上限なら
// errRoomFull を、画像の全体の量がquotaを超えるなら errImagesFull を返す。
func (s *Store) Insert(ctx context.Context, m Message, max int, blobs [][]byte, quota int64) (id int64, remaining int, err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, err
	}
	defer tx.Rollback()
	id, remaining, err = insertTx(ctx, tx, m, max)
	if err == nil {
		err = insertImages(ctx, tx, id, blobs, quota)
	}
	if errors.Is(err, errImagesFull) {
		return 0, remaining + 1, err
	}
	if err != nil {
		return 0, 0, err
	}
	return id, remaining, tx.Commit()
}

// insertTx は、上限を確かめてから発言を書く。サーバーが書く結果(via=system)と
// 封筒や投票への回答(kind=answer)は上限に数えず、上限に達した部屋にも書ける。
// 回答の数は、封筒や投票ごとの上限で抑える。
func insertTx(ctx context.Context, tx *sql.Tx, m Message, max int) (id int64, remaining int, err error) {
	n, err := countTx(ctx, tx, m.Room)
	if err != nil {
		return 0, 0, err
	}
	if counted(m) {
		if n >= max {
			return 0, 0, errRoomFull
		}
		n++
	}
	if m.Kind == "" {
		m.Kind = "message"
	}
	var data, ref any
	if m.Seal != nil || m.Result != nil || m.Images != nil || m.Reply != nil {
		b, err := json.Marshal(messageData{m.Seal, m.Result, m.Images, m.Reply})
		if err != nil {
			return 0, 0, err
		}
		data = string(b)
	}
	if m.Ref != 0 {
		ref = m.Ref
	}
	res, err := tx.ExecContext(ctx,
		`INSERT INTO messages (room, author, body, via, account, created_at, kind, ref, data) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		m.Room, m.Author, m.Body, m.Via, m.Account, time.Now().UTC().Format(timeFormat), m.Kind, ref, data)
	if err != nil {
		return 0, 0, err
	}
	if id, err = res.LastInsertId(); err != nil {
		return 0, 0, err
	}
	return id, max - n, nil
}

// countedSQL は、部屋の上限に数える発言を選ぶ条件。counted と同じにする。
const countedSQL = `(via <> 'system' AND kind <> 'answer')`

func counted(m Message) bool { return m.Via != "system" && m.Kind != "answer" }

// countTx は、部屋の上限に数える発言の数を返す。
func countTx(ctx context.Context, tx *sql.Tx, room string) (n int, err error) {
	err = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM messages WHERE room = ? AND `+countedSQL, room).Scan(&n)
	return n, err
}

func (s *Store) query(ctx context.Context, where string, args ...any) ([]Message, error) {
	return queryMessages(ctx, s.db, where, args...)
}

type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

func queryMessages(ctx context.Context, q querier, where string, args ...any) ([]Message, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, room, author, body, via, account, created_at, kind, COALESCE(ref, 0), COALESCE(data, '') FROM messages `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Message{} // JSONで null ではなく [] にする
	for rows.Next() {
		var m Message
		var data string
		if err := rows.Scan(&m.ID, &m.Room, &m.Author, &m.Body, &m.Via, &m.Account, &m.CreatedAt, &m.Kind, &m.Ref, &data); err != nil {
			return nil, err
		}
		if data != "" {
			var d messageData
			if err := json.Unmarshal([]byte(data), &d); err != nil {
				return nil, fmt.Errorf("発言 %d のdata: %w", m.ID, err)
			}
			m.Seal, m.Result, m.Images, m.Reply = d.Seal, d.Result, d.Images, d.Reply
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
	// SQLiteでは、MAX(id) と並べた created_at などはその最大の行の値になる。
	rows, err := s.db.QueryContext(ctx, `
		SELECT room, SUM`+countedSQL+`, COUNT(DISTINCT CASE WHEN via <> 'system' THEN account || char(10) || author END), MAX(id) AS last, created_at, account, via
		FROM messages GROUP BY room ORDER BY last DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Room{}
	for rows.Next() {
		var r Room
		if err := rows.Scan(&r.Room, &r.Messages, &r.Participants, &r.lastID, &r.LastMessageAt, &r.lastAccount, &r.lastVia); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// Search は本文と、画像の説明から探す。
func (s *Store) Search(ctx context.Context, text, room string, limit int) ([]Message, error) {
	return s.query(ctx, `WHERE (body LIKE ?1 ESCAPE '\' OR EXISTS (
			SELECT 1 FROM json_each(messages.data, '$.images') WHERE json_extract(value, '$.alt') LIKE ?1 ESCAPE '\'))
		AND (?2 = '' OR room = ?2) ORDER BY messages.id DESC LIMIT ?3`,
		"%"+likeEscaper.Replace(text)+"%", room, limit)
}
