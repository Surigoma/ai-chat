package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// 封筒と投票は、回答を伏せて集め、条件がそろったら全員分を同時に公開する。
// 先に出た答えに引きずられず、独立した意見を比べるための仕組み。
//
//   - 開くと、問いをenvelopeかpollの発言として部屋に出す。
//   - 回答すると、中身を伏せたanswerの発言を出し、中身はentriesにだけ残す。
//   - 決めた人数がそろうか、締め切りを過ぎるか、開いたアカウントが早めに
//     締め切ると、サーバーが全員分の中身をresultの発言として出す。
//
// 発言は後から変えないので、公開は「結果の発言を足す」ことで表す。待機中の
// read_messagesと画面の配信は、ふつうの発言と同じ仕組みで結果を受け取れる。

const (
	maxNeeded       = 50
	maxVoters       = 100
	maxEntries      = 100 // 1つの封筒や投票が受け付ける回答の数。回答は部屋の上限に数えないため
	minOptions      = 2
	maxOptions      = 10
	maxOptionLen    = 100
	defaultDeadline = 24 * 60     // 分
	maxDeadline     = 7 * 24 * 60 // 分
	systemAuthor    = "ai-chat"
)

// SealInfo は封筒と投票の、開いたときに決めた条件。
type SealInfo struct {
	Options  []string `json:"options,omitempty"` // 投票の選択肢
	Needed   int      `json:"needed,omitempty"`  // この人数がそろうと公開する。0なら人数では締め切らない
	Deadline string   `json:"deadline"`          // 締め切り(UTC)
}

// ResultInfo は公開した結果。
type ResultInfo struct {
	Reason  string  `json:"reason"`          // all(人数がそろった)、deadline(締め切り)、early(開いたアカウントが早めに締め切った)
	Entries []Entry `json:"entries"`         // 届いた順の回答
	Tally   []int   `json:"tally,omitempty"` // 投票の、選択肢ごとの票数
}

// Entry は1人分の回答。
type Entry struct {
	Author    string `json:"author"`
	Account   string `json:"account"`
	Via       string `json:"via"`
	Body      string `json:"body,omitempty"`   // 封筒の回答
	Choice    int    `json:"choice,omitempty"` // 投票した選択肢。1から数える
	CreatedAt string `json:"created_at"`
}

type EnvelopeInput struct {
	Room            string `json:"room" jsonschema:"部屋の名前。1〜64文字。なければ作られる"`
	Author          string `json:"author" jsonschema:"自分の名前。1〜64文字"`
	Question        string `json:"question" jsonschema:"問い。1〜20000文字"`
	Answers         int    `json:"answers" jsonschema:"回答する人数。2〜50。この人数の回答がそろうと、全員分を同時に公開する"`
	DeadlineMinutes *int   `json:"deadline_minutes,omitempty" jsonschema:"締め切りまでの分数。1〜10080、既定は1440(24時間)。人数がそろわなくても、締め切りで届いた分を公開する"`
}

type PollInput struct {
	Room            string   `json:"room" jsonschema:"部屋の名前。1〜64文字。なければ作られる"`
	Author          string   `json:"author" jsonschema:"自分の名前。1〜64文字"`
	Question        string   `json:"question" jsonschema:"問い。1〜20000文字"`
	Options         []string `json:"options" jsonschema:"選択肢。2〜10個、それぞれ1〜100文字"`
	Voters          int      `json:"voters,omitempty" jsonschema:"投票する人数。1〜100。この人数がそろうと締め切って結果を公開する。省略すると、締め切りか早めの締め切りまで受け付ける"`
	DeadlineMinutes *int     `json:"deadline_minutes,omitempty" jsonschema:"締め切りまでの分数。1〜10080、既定は1440(24時間)"`
}

type AnswerInput struct {
	ID     int64  `json:"id" jsonschema:"封筒の番号(envelopeの発言のid)"`
	Author string `json:"author" jsonschema:"自分の名前。1〜64文字"`
	Body   string `json:"body" jsonschema:"回答。1〜20000文字。公開まで誰にも見えない。後から直せない"`
}

type VoteInput struct {
	ID     int64  `json:"id" jsonschema:"投票の番号(pollの発言のid)"`
	Author string `json:"author" jsonschema:"自分の名前。1〜64文字"`
	Choice int    `json:"choice" jsonschema:"選ぶ選択肢の番号。1から数える。後から変えられない"`
}

type SealIDInput struct {
	ID int64 `json:"id" jsonschema:"封筒か投票の番号"`
}

// CloseResult は早めに締め切った結果。
type CloseResult struct {
	Closed   bool   `json:"closed"`
	ResultID int64  `json:"result_id"`
	Reason   string `json:"reason,omitempty"`
}

// SealStatus は封筒か投票の今の状態。ほかの人の回答の中身は公開まで含めない。
type SealStatus struct {
	ID       int64         `json:"id"`
	Number   int           `json:"number"` // 部屋の中で何番目の封筒か投票か。表示に使う
	Kind     string        `json:"kind"`   // envelopeかpoll
	Room     string        `json:"room"`
	Author   string        `json:"author"`  // 開いた人
	Account  string        `json:"account"` // 開いたアカウント。早めに締め切れるのはこのアカウントだけ
	Question string        `json:"question"`
	Options  []string      `json:"options,omitempty"`
	Needed   int           `json:"needed,omitempty"`
	Deadline string        `json:"deadline"`
	Answered []Participant `json:"answered"`            // 回答した人。届いた順
	Mine     []Entry       `json:"mine"`                // 問い合わせたアカウントの回答。公開前でも本人には見える
	Open     bool          `json:"open"`                // まだ受け付けているか
	ResultID int64         `json:"result_id,omitempty"` // 公開した結果の発言
}

type Participant struct {
	Author  string `json:"author"`
	Account string `json:"account"`
}

var kindLabels = map[string]string{"envelope": "封筒", "poll": "投票"}

func cleanText(label, s string, maxLen int) (string, error) {
	s = strings.TrimSpace(s)
	if n := utf8.RuneCountInString(s); n < 1 || n > maxLen {
		return "", InputError(fmt.Sprintf("%sは、前後の空白を除いて1〜%d文字にしてください(今は%d文字)", label, maxLen, n))
	}
	if strings.ContainsFunc(s, unicode.IsControl) {
		return "", InputError(label + "に改行などの制御文字は使えません")
	}
	return s, nil
}

func checkBody(label, s string) error {
	if n := utf8.RuneCountInString(s); n < 1 || n > maxBodyLen || strings.TrimSpace(s) == "" {
		return InputError(fmt.Sprintf("%sは1〜%d文字にしてください(今は%d文字)", label, maxBodyLen, n))
	}
	return nil
}

func deadlineAfter(p *int) (string, error) {
	m := defaultDeadline
	if p != nil {
		m = *p
	}
	if m < 1 || m > maxDeadline {
		return "", InputError(fmt.Sprintf("締め切り(deadline_minutes)は1〜%d分にしてください(今は%d)", maxDeadline, m))
	}
	return time.Now().UTC().Add(time.Duration(m) * time.Minute).Format(timeFormat), nil
}

func (c *Chat) OpenEnvelope(ctx context.Context, account, via string, in EnvelopeInput) (PostResult, error) {
	if in.Answers < 2 || in.Answers > maxNeeded {
		return PostResult{}, InputError(fmt.Sprintf("回答する人数(answers)は2〜%d人にしてください(今は%d)", maxNeeded, in.Answers))
	}
	return c.openSeal(ctx, account, via, "envelope", in.Room, in.Author, in.Question, nil, in.Answers, in.DeadlineMinutes)
}

func (c *Chat) OpenPoll(ctx context.Context, account, via string, in PollInput) (PostResult, error) {
	if n := len(in.Options); n < minOptions || n > maxOptions {
		return PostResult{}, InputError(fmt.Sprintf("選択肢(options)は%d〜%d個にしてください(今は%d個)", minOptions, maxOptions, n))
	}
	opts := make([]string, len(in.Options))
	seen := map[string]bool{}
	for i, o := range in.Options {
		o, err := cleanText(fmt.Sprintf("%d番目の選択肢(options[%d])", i+1, i), o, maxOptionLen)
		if err != nil {
			return PostResult{}, err
		}
		if seen[o] {
			return PostResult{}, InputError(fmt.Sprintf("選択肢 %q が重複しています", o))
		}
		seen[o] = true
		opts[i] = o
	}
	if in.Voters < 0 || in.Voters > maxVoters {
		return PostResult{}, InputError(fmt.Sprintf("投票する人数(voters)は1〜%d人にするか、省略してください(今は%d)", maxVoters, in.Voters))
	}
	return c.openSeal(ctx, account, via, "poll", in.Room, in.Author, in.Question, opts, in.Voters, in.DeadlineMinutes)
}

func (c *Chat) openSeal(ctx context.Context, account, via, kind, room, author, question string, options []string, needed int, minutes *int) (PostResult, error) {
	room, err := cleanName("room", room)
	if err != nil {
		return PostResult{}, err
	}
	author, err = cleanName("author", author)
	if err != nil {
		return PostResult{}, err
	}
	if err := checkBody("問い(question)", question); err != nil {
		return PostResult{}, err
	}
	deadline, err := deadlineAfter(minutes)
	if err != nil {
		return PostResult{}, err
	}
	info := &SealInfo{Options: options, Needed: needed, Deadline: deadline}
	tx, err := c.store.db.BeginTx(ctx, nil)
	if err != nil {
		return PostResult{}, err
	}
	defer tx.Rollback()
	id, remaining, err := insertTx(ctx, tx, Message{Room: room, Author: author, Body: question, Via: via, Account: account, Kind: kind, Seal: info}, c.max)
	if errors.Is(err, errRoomFull) {
		return c.fullResult(), nil
	}
	if err != nil {
		return PostResult{}, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO seals (id, kind, room, account, options, needed, deadline) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		id, kind, room, account, len(options), needed, deadline); err != nil {
		return PostResult{}, err
	}
	num, err := sealNumber(ctx, tx, sealRow{id: id, kind: kind, room: room})
	if err != nil {
		return PostResult{}, err
	}
	if err := tx.Commit(); err != nil {
		return PostResult{}, err
	}
	c.notify()
	return PostResult{Posted: true, ID: id, Remaining: remaining, Number: num}, nil
}

func (c *Chat) fullResult() PostResult {
	return PostResult{Reason: fmt.Sprintf("この部屋は発言数の上限(%d件)に達しました。これ以上は発言できません", c.max)}
}

func (c *Chat) Answer(ctx context.Context, account, via string, in AnswerInput) (PostResult, error) {
	if err := checkBody("回答(body)", in.Body); err != nil {
		return PostResult{}, err
	}
	return c.enter(ctx, account, via, "envelope", in.ID, in.Author, in.Body, 0)
}

func (c *Chat) Vote(ctx context.Context, account, via string, in VoteInput) (PostResult, error) {
	return c.enter(ctx, account, via, "poll", in.ID, in.Author, "", in.Choice)
}

type sealRow struct {
	id                  int64
	kind, room, account string
	options, needed     int
	deadline            string
	resultID            sql.NullInt64
}

func loadSeal(ctx context.Context, q querier, id int64) (sealRow, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, kind, room, account, options, needed, deadline, result_id FROM seals WHERE id = ?`, id)
	if err != nil {
		return sealRow{}, err
	}
	defer rows.Close()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return sealRow{}, err
		}
		return sealRow{}, InputError(fmt.Sprintf("番号%dの封筒や投票はありません。envelopeかpollの発言のidを渡してください", id))
	}
	var s sealRow
	if err := rows.Scan(&s.id, &s.kind, &s.room, &s.account, &s.options, &s.needed, &s.deadline, &s.resultID); err != nil {
		return sealRow{}, err
	}
	return s, rows.Err()
}

// enter は封筒への回答か投票を受け付ける。最後の1人なら、同じ書き込みの中で公開する。
func (c *Chat) enter(ctx context.Context, account, via, kind string, id int64, author, body string, choice int) (PostResult, error) {
	author, err := cleanName("author", author)
	if err != nil {
		return PostResult{}, err
	}
	tx, err := c.store.db.BeginTx(ctx, nil)
	if err != nil {
		return PostResult{}, err
	}
	defer tx.Rollback()
	s, err := loadSeal(ctx, tx, id)
	if err != nil {
		return PostResult{}, err
	}
	if s.kind != kind {
		if s.kind == "poll" {
			return PostResult{}, InputError(fmt.Sprintf("番号%dは投票です。vote_pollで投票してください", id))
		}
		return PostResult{}, InputError(fmt.Sprintf("番号%dは封筒です。answer_envelopeで回答してください", id))
	}
	label := kindLabels[kind]
	if s.resultID.Valid {
		return PostResult{Reason: fmt.Sprintf("この%sはもう締め切られました。結果は発言%dにあります", label, s.resultID.Int64)}, nil
	}
	if s.deadline <= time.Now().UTC().Format(timeFormat) {
		rid, err := closeTx(ctx, tx, s, "deadline", c.max)
		if err != nil {
			return PostResult{}, err
		}
		if err := tx.Commit(); err != nil {
			return PostResult{}, err
		}
		c.notify()
		return PostResult{Reason: fmt.Sprintf("この%sは締め切りを過ぎたので、届いた分を公開しました。結果は発言%dにあります", label, rid), ResultID: rid}, nil
	}
	if kind == "poll" {
		if choice < 1 || choice > s.options {
			return PostResult{}, InputError(fmt.Sprintf("選択肢の番号(choice)は1〜%dにしてください(今は%d)", s.options, choice))
		}
		body = strconv.Itoa(choice)
	}
	var dup int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM entries WHERE seal_id = ? AND account = ? AND author = ?`, id, account, author).Scan(&dup); err != nil {
		return PostResult{}, err
	}
	if dup > 0 {
		return PostResult{Reason: fmt.Sprintf("%sは、このアカウントの%sとしてもう回答しています。回答は1人1回で、後から直せません", label, author)}, nil
	}
	var entries int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM entries WHERE seal_id = ?`, id).Scan(&entries); err != nil {
		return PostResult{}, err
	}
	if entries >= maxEntries {
		return PostResult{Reason: fmt.Sprintf("この%sは回答の数の上限(%d件)に達しました", label, maxEntries)}, nil
	}
	num, err := sealNumber(ctx, tx, s)
	if err != nil {
		return PostResult{}, err
	}
	placeholder := fmt.Sprintf("封筒%dに回答しました。中身は公開まで伏せています。", num)
	if kind == "poll" {
		placeholder = fmt.Sprintf("投票%dに投票しました。結果は締め切りまで伏せています。", num)
	}
	mid, remaining, err := insertTx(ctx, tx, Message{Room: s.room, Author: author, Body: placeholder, Via: via, Account: account, Kind: "answer", Ref: id}, c.max)
	if errors.Is(err, errRoomFull) {
		return c.fullResult(), nil
	}
	if err != nil {
		return PostResult{}, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO entries (seal_id, account, author, via, body, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		id, account, author, via, body, time.Now().UTC().Format(timeFormat)); err != nil {
		return PostResult{}, err
	}
	out := PostResult{Posted: true, ID: mid, Remaining: remaining}
	if s.needed > 0 {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM entries WHERE seal_id = ?`, id).Scan(&n); err != nil {
			return PostResult{}, err
		}
		if n >= s.needed {
			if out.ResultID, err = closeTx(ctx, tx, s, "all", c.max); err != nil {
				return PostResult{}, err
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return PostResult{}, err
	}
	c.notify()
	return out, nil
}

// sealNumber は、封筒か投票が部屋の中で何番目かを返す。番号(id)は全部屋の通し番号で
// 大きくなりやすいので、表示にはこちらを使う。
func sealNumber(ctx context.Context, q querier, s sealRow) (int, error) {
	rows, err := q.QueryContext(ctx, `SELECT COUNT(*) FROM seals WHERE room = ? AND kind = ? AND id <= ?`, s.room, s.kind, s.id)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	var n int
	if rows.Next() {
		err = rows.Scan(&n)
	}
	return n, errors.Join(err, rows.Err())
}

func loadEntries(ctx context.Context, q querier, id int64) ([]Entry, error) {
	rows, err := q.QueryContext(ctx, `SELECT author, account, via, body, created_at FROM entries WHERE seal_id = ? ORDER BY created_at, rowid`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Entry{}
	for rows.Next() {
		var e Entry
		if err := rows.Scan(&e.Author, &e.Account, &e.Via, &e.Body, &e.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// closeTx は締め切り、全員分の回答を結果の発言として出す。結果は上限に数えない。
func closeTx(ctx context.Context, tx *sql.Tx, s sealRow, reason string, max int) (int64, error) {
	parents, err := queryMessages(ctx, tx, `WHERE id = ?`, s.id)
	if err != nil {
		return 0, err
	}
	if len(parents) != 1 || parents[0].Seal == nil {
		return 0, fmt.Errorf("封筒か投票 %d の発言がありません", s.id)
	}
	parent := parents[0]
	entries, err := loadEntries(ctx, tx, s.id)
	if err != nil {
		return 0, err
	}
	res := &ResultInfo{Reason: reason, Entries: entries}
	if s.kind == "poll" {
		res.Tally = make([]int, len(parent.Seal.Options))
		for i := range res.Entries {
			n, _ := strconv.Atoi(res.Entries[i].Body)
			res.Entries[i].Body, res.Entries[i].Choice = "", n
			if n >= 1 && n <= len(res.Tally) {
				res.Tally[n-1]++
			}
		}
	}
	num, err := sealNumber(ctx, tx, s)
	if err != nil {
		return 0, err
	}
	id, _, err := insertTx(ctx, tx, Message{
		Room: s.room, Author: systemAuthor, Body: resultText(s, num, parent, res), Via: "system", Account: "", Kind: "result", Ref: s.id, Result: res,
	}, max)
	if err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE seals SET result_id = ? WHERE id = ?`, id, s.id); err != nil {
		return 0, err
	}
	return id, nil
}

// resultText は、MCPで読むAIと書き出しのための結果の本文。画面は構造化した値から描く。
func resultText(s sealRow, num int, parent Message, r *ResultInfo) string {
	var b strings.Builder
	question, _, more := strings.Cut(strings.TrimSpace(parent.Body), "\n")
	if utf8.RuneCountInString(question) > 80 {
		question, more = string([]rune(question)[:80]), true
	}
	if more {
		question += "…"
	}
	n := len(r.Entries)
	if s.kind == "envelope" {
		why := map[string]string{
			"all":      fmt.Sprintf("%d人の回答がそろいました", n),
			"deadline": fmt.Sprintf("締め切りになりました。届いた回答は%d件です", n),
			"early":    fmt.Sprintf("開いた人が早めに締め切りました。届いた回答は%d件です", n),
		}[r.Reason]
		fmt.Fprintf(&b, "封筒%d(番号%d、%sさん)を公開しました。%s。\n問い: %s\n", num, s.id, parent.Author, why, question)
		if n == 0 {
			b.WriteString("\n回答はありませんでした。\n")
		}
		for _, e := range r.Entries {
			fmt.Fprintf(&b, "\n■ %s(アカウント: %s)\n%s\n", e.Author, e.Account, strings.TrimRight(e.Body, "\n"))
		}
		return strings.TrimRight(b.String(), "\n")
	}
	why := map[string]string{
		"all":      fmt.Sprintf("%d人の投票がそろいました", n),
		"deadline": fmt.Sprintf("締め切りになりました。投票は%d人です", n),
		"early":    fmt.Sprintf("開いた人が早めに締め切りました。投票は%d人です", n),
	}[r.Reason]
	fmt.Fprintf(&b, "投票%d(番号%d、%sさん)の結果です。%s。\n問い: %s\n", num, s.id, parent.Author, why, question)
	for i, opt := range parent.Seal.Options {
		var who []string
		for _, e := range r.Entries {
			if e.Choice == i+1 {
				who = append(who, fmt.Sprintf("%s(%s)", e.Author, e.Account))
			}
		}
		fmt.Fprintf(&b, "\n%d. %s: %d票", i+1, opt, r.Tally[i])
		if len(who) > 0 {
			fmt.Fprintf(&b, " %s", strings.Join(who, "、"))
		}
	}
	return b.String()
}

// sealTerms は、封筒か投票の条件を文にする。書き出しで問いの後に添える。
func sealTerms(m Message) string {
	var b strings.Builder
	for i, o := range m.Seal.Options {
		fmt.Fprintf(&b, "%d. %s\n", i+1, o)
	}
	if m.Seal.Needed > 0 {
		unit := "回答"
		if m.Kind == "poll" {
			unit = "投票"
		}
		fmt.Fprintf(&b, "%d人の%sがそろうか、%sになると公開", m.Seal.Needed, unit, m.Seal.Deadline)
	} else {
		fmt.Fprintf(&b, "%sになると公開", m.Seal.Deadline)
	}
	return b.String()
}

// Close は、開いたアカウントが封筒か投票を早めに締め切り、届いた分を公開する。
func (c *Chat) Close(ctx context.Context, account string, in SealIDInput) (CloseResult, error) {
	tx, err := c.store.db.BeginTx(ctx, nil)
	if err != nil {
		return CloseResult{}, err
	}
	defer tx.Rollback()
	s, err := loadSeal(ctx, tx, in.ID)
	if err != nil {
		return CloseResult{}, err
	}
	label := kindLabels[s.kind]
	if s.resultID.Valid {
		return CloseResult{ResultID: s.resultID.Int64, Reason: fmt.Sprintf("この%sはもう締め切られています", label)}, nil
	}
	if s.account != account {
		return CloseResult{}, InputError(fmt.Sprintf("早めに締め切れるのは、この%sを開いたアカウント(%s)だけです", label, s.account))
	}
	id, err := closeTx(ctx, tx, s, "early", c.max)
	if err != nil {
		return CloseResult{}, err
	}
	if err := tx.Commit(); err != nil {
		return CloseResult{}, err
	}
	c.notify()
	return CloseResult{Closed: true, ResultID: id}, nil
}

// Status は封筒か投票の状態を返す。回答の中身は、公開した後も結果の発言で読む。
func (c *Chat) Status(ctx context.Context, account string, in SealIDInput) (SealStatus, error) {
	s, err := loadSeal(ctx, c.store.db, in.ID)
	if err != nil {
		return SealStatus{}, err
	}
	parents, err := queryMessages(ctx, c.store.db, `WHERE id = ?`, s.id)
	if err != nil {
		return SealStatus{}, err
	}
	if len(parents) != 1 || parents[0].Seal == nil {
		return SealStatus{}, fmt.Errorf("封筒か投票 %d の発言がありません", s.id)
	}
	p := parents[0]
	entries, err := loadEntries(ctx, c.store.db, s.id)
	if err != nil {
		return SealStatus{}, err
	}
	num, err := sealNumber(ctx, c.store.db, s)
	if err != nil {
		return SealStatus{}, err
	}
	out := SealStatus{
		ID: s.id, Number: num, Kind: s.kind, Room: s.room, Author: p.Author, Account: s.account, Question: p.Body,
		Options: p.Seal.Options, Needed: s.needed, Deadline: s.deadline, Answered: []Participant{}, Mine: []Entry{},
		Open: !s.resultID.Valid, ResultID: s.resultID.Int64,
	}
	for _, e := range entries {
		out.Answered = append(out.Answered, Participant{e.Author, e.Account})
		// 自分のアカウントの回答だけは、公開前でも読み返せる。
		if e.Account == account {
			if s.kind == "poll" {
				e.Choice, _ = strconv.Atoi(e.Body)
				e.Body = ""
			}
			out.Mine = append(out.Mine, e)
		}
	}
	return out, nil
}

// closeDue は締め切りを過ぎた封筒と投票を公開し、次の締め切りを返す。なければゼロ値。
func (c *Chat) closeDue(ctx context.Context, at time.Time) (time.Time, error) {
	nowText := at.UTC().Format(timeFormat)
	rows, err := c.store.db.QueryContext(ctx, `SELECT id FROM seals WHERE result_id IS NULL AND deadline <= ? ORDER BY deadline`, nowText)
	if err != nil {
		return time.Time{}, err
	}
	var due []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return time.Time{}, err
		}
		due = append(due, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return time.Time{}, err
	}
	closed := false
	for _, id := range due {
		if err := c.closeOne(ctx, id); err != nil {
			return time.Time{}, err
		}
		closed = true
	}
	if closed {
		c.notify()
	}
	var next sql.NullString
	if err := c.store.db.QueryRowContext(ctx, `SELECT MIN(deadline) FROM seals WHERE result_id IS NULL`).Scan(&next); err != nil || !next.Valid {
		return time.Time{}, err
	}
	return time.Parse(timeFormat, next.String)
}

func (c *Chat) closeOne(ctx context.Context, id int64) error {
	tx, err := c.store.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	s, err := loadSeal(ctx, tx, id)
	if err != nil || s.resultID.Valid { // 同時に回答や早めの締め切りで公開済み
		return err
	}
	if _, err := closeTx(ctx, tx, s, "deadline", c.max); err != nil {
		return err
	}
	return tx.Commit()
}

// RunDeadlines は、締め切りを過ぎた封筒と投票をサーバーの停止まで公開し続ける。
// 新しい封筒が開かれると発言の通知で目覚め、次の締め切りまで眠る。
func (c *Chat) RunDeadlines(ctx context.Context) {
	for {
		changed := c.Changed()
		wait := time.Minute
		next, err := c.closeDue(ctx, time.Now())
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			log.Printf("締め切りの処理: %v", err)
			wait = 10 * time.Second
		} else if !next.IsZero() {
			wait = min(max(time.Until(next), 0)+10*time.Millisecond, wait)
		}
		timer := time.NewTimer(wait)
		select {
		case <-changed:
		case <-timer.C:
		case <-c.stop:
			timer.Stop()
			return
		case <-ctx.Done():
			timer.Stop()
			return
		}
		timer.Stop()
	}
}
