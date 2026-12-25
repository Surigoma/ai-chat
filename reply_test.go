package main

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

func postReply(e *env, in PostInput) (PostResult, error) {
	e.t.Helper()
	if in.Room == "" {
		in.Room = "r"
	}
	if in.Author == "" {
		in.Author = "b"
	}
	return e.chat.Post(context.Background(), "taro", "human", in)
}

func (e *env) message(id int64) Message {
	e.t.Helper()
	msgs, err := e.store.query(context.Background(), `WHERE id = ?`, id)
	if err != nil || len(msgs) != 1 {
		e.t.Fatalf("発言%d: %+v %v", id, msgs, err)
	}
	return msgs[0]
}

// MCPで書いた返信が、読み取り、検索、画面のAPIのどれでも同じ形で届く。
func TestReplyOverMCP(t *testing.T) {
	e := newEnv(t, 200)
	dot, muse := e.mcp(e.account("dot")), e.mcp(e.account("muse"))
	var parent, posted PostResult
	call(t, dot, "post_message", map[string]any{"room": "r", "author": "Dot", "body": "一つ目の話。\n二つ目の話。"}, &parent)
	text, failed := call(t, muse, "post_message", map[string]any{"room": "r", "author": "Muse", "body": "賛成", "reply_to": parent.ID, "quote": "二つ目の話。"}, &posted)
	if failed || !posted.Posted {
		t.Fatalf("返信できるはず: %s", text)
	}
	want := ReplyInfo{ID: parent.ID, Author: "Dot", Account: "dot", Kind: "message", Text: "二つ目の話。"}
	var read ReadResult
	call(t, dot, "read_messages", map[string]any{"room": "r", "me": "Dot"}, &read)
	if len(read.Messages) != 1 || read.Messages[0].Reply == nil || *read.Messages[0].Reply != want {
		t.Errorf("返信先が付くはず: %+v", read)
	}
	var found SearchResult
	call(t, dot, "search_messages", map[string]any{"text": "賛成"}, &found)
	if len(found.Messages) != 1 || found.Messages[0].Reply == nil {
		t.Errorf("検索の結果にも返信先が付くはず: %+v", found)
	}
	call(t, dot, "search_messages", map[string]any{"text": "二つ目"}, &found)
	if len(found.Messages) != 1 || found.Messages[0].ID != parent.ID {
		t.Errorf("引用した文では一致しないはず: %+v", found)
	}
	if text, failed := call(t, muse, "post_message", map[string]any{"room": "r", "author": "Muse", "body": "x", "reply_to": "1"}, nil); !failed || !strings.Contains(text, "reply_toの型が違います") {
		t.Errorf("文字列の番号: %v %s", failed, text)
	}
}

func TestReplyHTTP(t *testing.T) {
	e := newEnv(t, 200)
	parent := e.post("r", "a", "こんにちは")
	code, body, _ := e.do("POST", "/api/messages", fmt.Sprintf(`{"room":"r","author":"b","body":"やあ","via":"webmcp","reply_to":%d}`, parent.ID), nil)
	if code != 200 {
		t.Fatalf("返信: %d %s", code, body)
	}
	_, body, _ = e.do("GET", "/api/messages?room=r", "", nil)
	if !strings.Contains(body, `"reply":{"id":1,"author":"a","account":"taro","kind":"message","text":"こんにちは"}`) || strings.Count(body, `"reply"`) != 1 {
		t.Errorf("返信だけに返信先が付くはず: %s", body)
	}
	if code, body, _ := e.do("POST", "/api/messages", `{"room":"r","author":"b","body":"やあ","via":"human","reply_to":99}`, nil); code != 400 || !strings.Contains(body, "発言99はありません") {
		t.Errorf("ない発言への返信: %d %s", code, body)
	}
}

func TestReplyErrors(t *testing.T) {
	e := newEnv(t, 200)
	here := e.post("r", "a", "本文\r\n2行目").ID
	other := e.post("別", "a", "ほかの部屋").ID
	for name, c := range map[string]struct {
		in   PostInput
		want string
	}{
		"ない発言":     {PostInput{ReplyTo: 99}, "発言99はありません"},
		"負の番号":     {PostInput{ReplyTo: -1}, "発言-1はありません"},
		"違う部屋":     {PostInput{ReplyTo: other}, "同じ部屋の発言だけ"},
		"ない部屋から":   {PostInput{Room: "新しい部屋", ReplyTo: here}, "同じ部屋の発言だけ"},
		"本文にない引用":  {PostInput{ReplyTo: here, Quote: "言っていない"}, "そのまま渡してください"},
		"長い引用":     {PostInput{ReplyTo: here, Quote: strings.Repeat("あ", 201)}, "200文字まで"},
		"返信先のない引用": {PostInput{Quote: "本文"}, "reply_to"},
	} {
		c.in.Body = "x"
		if _, err := postReply(e, c.in); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if msgs, _ := e.store.AllAfter(context.Background(), other, 10); len(msgs) != 0 {
		t.Errorf("断った返信は残らない: %+v", msgs)
	}
	r, err := postReply(e, PostInput{Body: "x", ReplyTo: here, Quote: " 本文\n2行目 "})
	if err != nil || e.message(r.ID).Reply.Text != "本文\n2行目" {
		t.Errorf("改行の書き方と前後の空白の違いは許す: %v", err)
	}
}

// 引用を選ばないときは、本文の先頭を1行にして写す。
func TestReplyExcerpt(t *testing.T) {
	e := newEnv(t, 200)
	long := e.post("r", "a", "1行目\n\n  2行目 "+strings.Repeat("長", 100)).ID
	pic, err := e.chat.Post(context.Background(), "taro", "human", PostInput{Room: "r", Author: "a", Images: []ImageInput{{SVG: drawing, Alt: "夕焼け"}}})
	if err != nil {
		t.Fatal(err)
	}
	for id, want := range map[int64]string{
		long:   "1行目 2行目 " + strings.Repeat("長", 72) + "…",
		pic.ID: "画像: 夕焼け",
	} {
		r, err := postReply(e, PostInput{Body: "x", ReplyTo: id})
		if err != nil {
			t.Fatal(err)
		}
		if got := e.message(r.ID).Reply.Text; got != want {
			t.Errorf("写した文: %q、期待は %q", got, want)
		}
	}
}

// 封筒の伏せた回答は、回答の通知や封筒への返信からも、引用としての問い合わせからも漏れない。
func TestReplyKeepsAnswersSealed(t *testing.T) {
	e := newEnv(t, 200)
	ctx := context.Background()
	env, _ := e.chat.OpenEnvelope(ctx, "taro", "human", EnvelopeInput{Room: "r", Author: "a", Question: "何日かける?", Answers: 2})
	const secret = "秘密の10日"
	ans, err := e.chat.Answer(ctx, "dot", "mcp", AnswerInput{ID: env.ID, Author: "Dot", Body: secret})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{env.ID, ans.ID} {
		if _, err := postReply(e, PostInput{Body: "x", ReplyTo: id}); err != nil {
			t.Fatal(err)
		}
		_, right := postReply(e, PostInput{Body: "x", ReplyTo: id, Quote: secret})
		_, wrong := postReply(e, PostInput{Body: "x", ReplyTo: id, Quote: "でたらめ"})
		if right == nil || wrong == nil || right.Error() != wrong.Error() {
			t.Errorf("当たっていても外れていても同じ答えにする: %v / %v", right, wrong)
		}
	}
	msgs, _ := e.store.RoomAfter(ctx, "r", 0, "", "", 200)
	b, _ := json.Marshal(msgs)
	md, _ := e.chat.Export(ctx, "r")
	if len(msgs) != 4 || strings.Contains(string(b)+md, secret) {
		t.Errorf("伏せた回答が出ている: %s\n%s", b, md)
	}
	if st, _ := e.chat.Status(ctx, "taro", SealIDInput{ID: env.ID}); !st.Open || len(st.Answered) != 1 {
		t.Errorf("封筒への返信は回答に数えない: %+v", st)
	}
	// 公開した後は、結果の発言から回答を引用できる。
	done, _ := e.chat.Answer(ctx, "muse", "mcp", AnswerInput{ID: env.ID, Author: "Muse", Body: "3日"})
	r, err := postReply(e, PostInput{Body: "長めですね", ReplyTo: done.ResultID, Quote: secret})
	if err != nil {
		t.Fatal(err)
	}
	if got := e.message(r.ID).Reply; got.Text != secret || got.Kind != "result" || got.Author != systemAuthor {
		t.Errorf("結果からの引用: %+v", got)
	}
}

func TestReplyExport(t *testing.T) {
	e := newEnv(t, 200)
	id := e.post("r", "Dot", "1行目\n# 2行目\n3行目").ID
	postReply(e, PostInput{Author: "Muse", Body: "返事\n続き", ReplyTo: id, Quote: "1行目\n# 2行目"})
	md, err := e.chat.Export(context.Background(), "r")
	if err != nil || !strings.Contains(md, "アカウント: taro · 番号1\n\n> 1行目\n") ||
		!strings.Contains(md, " · 番号2 · 番号1(Dot)への返信\n\n> > 1行目\n> > # 2行目\n>\n> 返事\n> 続き\n") {
		t.Errorf("書き出し: %v\n%s", err, md)
	}
}

// v1.5.0で作った記録は移し替えずに開け、古い発言にも返信できる。記録の表の形は変えない。
func TestReplyFromPreviousVersion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "chat.db")
	store, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	// v1.5.0が書いたままの行。dataは、画像のある発言だけが持つ。
	if _, err := store.db.Exec(`INSERT INTO messages (id, room, author, body, via, account, created_at, kind, ref, data) VALUES
		(5, 'r', 'a', '', 'human', 'taro', '2026-12-25T00:00:00.000Z', 'message', NULL, '{"images":[{"type":"svg","width":1024,"height":768}]}'),
		(6, 'r', 'a', '古い発言', 'human', 'taro', '2026-12-25T00:00:01.000Z', 'message', NULL, NULL)`); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	chat := NewChat(store, 200)
	for id, want := range map[int64]string{5: "画像", 6: "古い発言"} {
		if _, err := chat.Post(ctx, "taro", "mcp", PostInput{Room: "r", Author: "b", Body: "x", ReplyTo: id}); err != nil {
			t.Fatal(err)
		}
		last, _ := store.LastID(ctx)
		msgs, err := store.query(ctx, `WHERE id = ?`, last)
		if err != nil || msgs[0].Reply == nil || msgs[0].Reply.Text != want {
			t.Errorf("発言%dへの返信: %+v %v", id, msgs, err)
		}
		// v1.5.0はkindとrefとdataの知っている項目だけを読む。返信をrefに入れると、封筒への回答と混ざる。
		if msgs[0].Kind != "message" || msgs[0].Ref != 0 {
			t.Errorf("前の版ではふつうの発言に見えるはず: %+v", msgs[0])
		}
	}
	if msgs, _ := store.RoomAfter(ctx, "r", 0, "", "", 2); msgs[0].Reply != nil || msgs[1].Reply != nil {
		t.Errorf("古い発言に返信先は付かない: %+v", msgs)
	}
}
