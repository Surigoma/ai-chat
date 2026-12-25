package main

import (
	"cmp"
	"context"
	"fmt"
	"strings"
	"unicode/utf8"
)

// 返信は、ふつうの発言に「どの発言への返事か」を添えたもの。発言は後から変わらず消えも
// しないので、返信先の要点を書き込むときに写しておき、読む側が探しに行かなくて済むように
// する。写すのは発言に出ている本文だけで、封筒の伏せた回答(entries)には触れない。

const (
	maxQuoteLen = 200 // 選んで引用できる文字数
	excerptLen  = 80  // 引用を選ばないときに写す、本文の先頭の文字数
)

// ReplyInfo は返信先の発言の要点。すべてサーバーが記録から写す。
type ReplyInfo struct {
	ID      int64  `json:"id"`
	Author  string `json:"author"`
	Account string `json:"account"`
	Kind    string `json:"kind"`
	Text    string `json:"text"` // 引用した文。選んでいなければ本文の先頭
}

var newlines = strings.NewReplacer("\r\n", "\n", "\r", "\n")

// replyInfo は返信先を確かめて要点を写す。引用は、返信先の本文にある文だけを認め、
// 言っていないことを言ったように見せられないようにする。
func (c *Chat) replyInfo(ctx context.Context, room string, id int64, quote string) (*ReplyInfo, error) {
	quote = strings.TrimSpace(newlines.Replace(quote))
	if id == 0 {
		if quote != "" {
			return nil, InputError("引用(quote)を渡すときは、返信先の発言の番号(reply_to)も渡してください")
		}
		return nil, nil
	}
	msgs, err := c.store.query(ctx, `WHERE id = ?`, id)
	if err != nil {
		return nil, err
	}
	if len(msgs) == 0 {
		return nil, InputError(fmt.Sprintf("返信先(reply_to)の発言%dはありません。発言のidを渡してください", id))
	}
	m := msgs[0]
	if m.Room != room {
		return nil, InputError(fmt.Sprintf("発言%dは部屋「%s」にあります。返信(reply_to)できるのは同じ部屋の発言だけです", id, m.Room))
	}
	if n := utf8.RuneCountInString(quote); n > maxQuoteLen {
		return nil, InputError(fmt.Sprintf("引用(quote)は%d文字までにしてください(今は%d文字)", maxQuoteLen, n))
	}
	if !strings.Contains(newlines.Replace(m.Body), quote) {
		return nil, InputError(fmt.Sprintf("引用(quote)には、発言%dの本文にある文をそのまま渡してください", id))
	}
	return &ReplyInfo{ID: id, Author: m.Author, Account: m.Account, Kind: m.Kind, Text: cmp.Or(quote, excerpt(m))}, nil
}

// excerpt は本文の先頭を1行にして返す。本文がなければ画像の説明を返す。
func excerpt(m Message) string {
	text := strings.Join(strings.Fields(m.Body), " ")
	if text == "" && len(m.Images) > 0 {
		text = "画像"
		if alt := m.Images[0].Alt; alt != "" {
			text += ": " + alt
		}
	}
	if r := []rune(text); len(r) > excerptLen {
		text = string(r[:excerptLen]) + "…"
	}
	return text
}
