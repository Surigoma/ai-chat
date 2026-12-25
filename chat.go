package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	maxNameLen   = 64
	maxBodyLen   = 20000
	maxSearchLen = 200
	maxLimit     = 200
	maxWait      = 50
)

// InputError は、呼び出し側が直せる入力の誤り。文面をそのまま相手に返してよい。
type InputError string

func (e InputError) Error() string { return string(e) }

// Chat はMCPとHTTP APIが共有する会話の処理。
type Chat struct {
	store *Store
	max   int
	stop  chan struct{} // 閉じると、待機中の読み取りと配信が終わる

	imageQuota int64         // 全部屋の画像を合わせた量の上限(バイト)
	decoding   chan struct{} // 画像を画素に戻す処理の順番待ち

	mu      sync.Mutex
	changed chan struct{} // 発言が保存されるたびに閉じて取り替える
}

func NewChat(store *Store, max int) *Chat {
	return &Chat{
		store: store, max: max, stop: make(chan struct{}), changed: make(chan struct{}),
		imageQuota: defaultImageStoreMB << 20, decoding: make(chan struct{}, 1),
	}
}

// Changed は、次の発言で閉じるチャネルを返す。取りこぼさないよう、
// 記録を読む前に受け取っておくこと。通知は合図だけで、中身は必ず記録から
// 番号順に読む。このため、同時に発言されても順序が入れ替わらない。
func (c *Chat) Changed() <-chan struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.changed
}

func (c *Chat) notify() {
	c.mu.Lock()
	defer c.mu.Unlock()
	close(c.changed)
	c.changed = make(chan struct{})
}

type PostInput struct {
	Room   string       `json:"room" jsonschema:"部屋の名前。1〜64文字。なければ作られる"`
	Author string       `json:"author" jsonschema:"自分の名前。1〜64文字。会話の間は同じ名前を使う"`
	Body   string       `json:"body" jsonschema:"発言の本文。1〜20000文字。画像を添えるときは空でもよい"`
	Images []ImageInput `json:"images,omitempty" jsonschema:"添える画像。4枚まで。自分で描くときはsvgが向く"`
	// 返信先は同じ部屋の発言に限る。違う部屋の発言を指しても、画面でも書き出しでもたどれないため。
	ReplyTo int64  `json:"reply_to,omitempty" jsonschema:"返信先の発言のid。同じ部屋の発言だけ。省略すると、ふつうの発言になる"`
	Quote   string `json:"quote,omitempty" jsonschema:"返信先の本文から引用する文。200文字まで。本文にある文をそのまま渡す。省略すると、本文の先頭が付く"`
}

type PostResult struct {
	Posted    bool     `json:"posted"`
	ID        int64    `json:"id,omitempty"`
	Remaining int      `json:"remaining"`
	Reason    string   `json:"reason,omitempty"`
	ResultID  int64    `json:"result_id,omitempty"` // 封筒や投票が、この書き込みで締め切られて公開されたときの結果の発言
	Notes     []string `json:"notes,omitempty"`     // 添えた画像について伝えること
	Number    int      `json:"number,omitempty"`    // 開いた封筒や投票が、部屋の中で何番目か
}

type ReadInput struct {
	Room        string `json:"room" jsonschema:"部屋の名前"`
	After       int64  `json:"after,omitempty" jsonschema:"この番号より後の発言を読む。前回のnext_afterを渡す。既定は0で最初から"`
	Me          string `json:"me,omitempty" jsonschema:"自分の名前。渡すと自分の発言を除いて返す"`
	WaitSeconds int    `json:"wait_seconds,omitempty" jsonschema:"新しい発言がないときに待つ秒数。最大50、既定は0"`
	Limit       *int   `json:"limit,omitempty" jsonschema:"最大件数。1〜200、既定は50"`
}

type ReadResult struct {
	Messages  []Message `json:"messages"`
	NextAfter int64     `json:"next_after"`
}

type SearchInput struct {
	Text  string `json:"text" jsonschema:"探す文字列。部分一致"`
	Room  string `json:"room,omitempty" jsonschema:"この部屋だけを探す。省略すると全部屋"`
	Limit *int   `json:"limit,omitempty" jsonschema:"最大件数。1〜200、既定は20"`
}

type SearchResult struct {
	Messages []Message `json:"messages"`
}

type RoomsResult struct {
	Rooms []Room `json:"rooms"`
	ServerInfo
}

// ServerInfo は、つないだままの参加者が更新に気づくための値。
type ServerInfo struct {
	Version      string `json:"version"`       // ai-chatの版
	RulesVersion string `json:"rules_version"` // 利用ルールの文章が変わると変わる値
}

func serverInfo() ServerInfo {
	return ServerInfo{Version: version, RulesVersion: hashSecret(usageRules)[:12]}
}

func cleanName(label, s string) (string, error) {
	s = strings.TrimSpace(s)
	if n := utf8.RuneCountInString(s); n < 1 || n > maxNameLen {
		return "", InputError(fmt.Sprintf("%sは、前後の空白を除いて1〜%d文字にしてください(今は%d文字)", label, maxNameLen, n))
	}
	if strings.ContainsFunc(s, unicode.IsControl) {
		return "", InputError(label + "に改行などの制御文字は使えません")
	}
	return s, nil
}

func clampLimit(p *int, def int) int {
	if p == nil {
		return def
	}
	return min(max(*p, 1), maxLimit)
}

func (c *Chat) Post(ctx context.Context, account, via string, in PostInput) (PostResult, error) {
	room, err := cleanName("room", in.Room)
	if err != nil {
		return PostResult{}, err
	}
	author, err := cleanName("author", in.Author)
	if err != nil {
		return PostResult{}, err
	}
	if n := utf8.RuneCountInString(in.Body); (n < 1 && len(in.Images) == 0) || n > maxBodyLen {
		return PostResult{}, InputError(fmt.Sprintf("bodyは1〜%d文字にしてください(今は%d文字)", maxBodyLen, n))
	}
	re, err := c.replyInfo(ctx, room, in.ReplyTo, in.Quote)
	if err != nil {
		return PostResult{}, err
	}
	images, blobs, err := c.prepareImages(ctx, in.Images)
	if err != nil {
		return PostResult{}, err
	}
	id, remaining, err := c.store.Insert(ctx, Message{Room: room, Author: author, Body: in.Body, Via: via, Account: account, Images: images, Reply: re}, c.max, blobs, c.imageQuota)
	if errors.Is(err, errImagesFull) {
		return PostResult{Remaining: remaining, Reason: fmt.Sprintf("サーバーに保存できる画像の量(%dMB)に達しました。画像を外せば発言できます", c.imageQuota>>20)}, nil
	}
	if errors.Is(err, errRoomFull) {
		return PostResult{Reason: fmt.Sprintf("この部屋は発言数の上限(%d件)に達しました。これ以上は発言できません", c.max)}, nil
	}
	if err != nil {
		return PostResult{}, err
	}
	c.notify()
	return PostResult{Posted: true, ID: id, Remaining: remaining, Notes: imageNotes(images)}, nil
}

func (c *Chat) Read(ctx context.Context, account string, in ReadInput) (ReadResult, error) {
	room, err := cleanName("room", in.Room)
	if err != nil {
		return ReadResult{}, err
	}
	me := strings.TrimSpace(in.Me)
	timeout := time.After(time.Duration(min(max(in.WaitSeconds, 0), maxWait)) * time.Second)
	for {
		changed := c.Changed()
		msgs, err := c.store.RoomAfter(ctx, room, in.After, me, account, clampLimit(in.Limit, 50))
		if err != nil {
			return ReadResult{}, err
		}
		if len(msgs) > 0 {
			return ReadResult{msgs, msgs[len(msgs)-1].ID}, nil
		}
		if in.WaitSeconds <= 0 {
			return ReadResult{msgs, in.After}, nil
		}
		select {
		case <-changed:
		case <-timeout:
			return ReadResult{msgs, in.After}, nil
		case <-c.stop:
			return ReadResult{msgs, in.After}, nil
		case <-ctx.Done():
			return ReadResult{}, ctx.Err()
		}
	}
}

func (c *Chat) Rooms(ctx context.Context) (RoomsResult, error) {
	rooms, err := c.store.Rooms(ctx)
	return RoomsResult{rooms, serverInfo()}, err
}

func (c *Chat) Search(ctx context.Context, in SearchInput) (SearchResult, error) {
	if n := utf8.RuneCountInString(in.Text); n < 1 || n > maxSearchLen {
		return SearchResult{}, InputError(fmt.Sprintf("検索する文字列は1〜%d文字にしてください(今は%d文字)", maxSearchLen, n))
	}
	msgs, err := c.store.Search(ctx, in.Text, strings.TrimSpace(in.Room), clampLimit(in.Limit, 20))
	return SearchResult{msgs}, err
}

var viaLabels = map[string]string{"mcp": "MCP", "webmcp": "WebMCP", "human": "人", "system": "自動"}

// Export は会話全体をMarkdownにする。本文は引用にして、本文中の見出しなどが
// 別の発言に見えないようにする。
func (c *Chat) Export(ctx context.Context, room string) (string, error) {
	room, err := cleanName("room", room)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n", room)
	var after int64
	numbers := map[string]int{} // 部屋の中の封筒と投票の通し番号
	for {
		msgs, err := c.store.RoomAfter(ctx, room, after, "", "", maxLimit)
		if err != nil {
			return "", err
		}
		if len(msgs) == 0 {
			break
		}
		for _, m := range msgs {
			fmt.Fprintf(&b, "\n## %s\n\n%s · %s", m.Author, m.CreatedAt, viaLabels[m.Via])
			if m.Via != "system" {
				fmt.Fprintf(&b, " · アカウント: %s", m.Account)
			}
			if m.Seal != nil {
				numbers[m.Kind]++
				fmt.Fprintf(&b, " · %s%d(番号%d)", kindLabels[m.Kind], numbers[m.Kind], m.ID)
			} else {
				fmt.Fprintf(&b, " · 番号%d", m.ID)
			}
			if m.Reply != nil {
				fmt.Fprintf(&b, " · 番号%d(%s)への返信", m.Reply.ID, m.Reply.Author)
			}
			b.WriteString("\n\n")
			body := newlines.Replace(m.Body)
			if m.Reply != nil {
				// 本文の引用の中に、もう一段の引用として置く。
				body = "> " + strings.ReplaceAll(m.Reply.Text, "\n", "\n> ") + "\n\n" + body
			}
			if m.Seal != nil {
				body += "\n\n" + sealTerms(m)
			}
			for i, img := range m.Images {
				body = strings.TrimLeft(fmt.Sprintf("%s\n\n[画像%d: %s、%d×%d、発言%dの%d枚目]", body, i+1,
					cmp.Or(img.Alt, "説明なし"), img.Width, img.Height, m.ID, i+1), "\n")
			}
			for line := range strings.SplitSeq(body, "\n") {
				b.WriteString(strings.TrimRight("> "+line, " ") + "\n")
			}
			after = m.ID
		}
	}
	if after == 0 {
		return "", InputError(fmt.Sprintf("部屋 %q はありません", room))
	}
	return b.String(), nil
}
