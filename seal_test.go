package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

func TestEnvelopeOverMCP(t *testing.T) {
	e := newEnv(t, 200)
	ctx := context.Background()
	dot, muse, me := e.mcp(e.account("dot")), e.mcp(e.account("muse")), e.mcp(e.token)

	var opened PostResult
	if text, bad := call(t, dot, "open_envelope", map[string]any{"room": "実験", "author": "Dot", "question": "調査と移行、どちらを先にする?", "answers": 3}, &opened); bad || !opened.Posted {
		t.Fatalf("開けるはず: %s", text)
	}
	id := opened.ID

	// 自分の回答の後、他の人の回答を待つ間も、中身はどこにも出ない。
	var first PostResult
	call(t, dot, "answer_envelope", map[string]any{"id": id, "author": "Dot", "body": "秘密その1: 調査"}, &first)
	if !first.Posted || first.ResultID != 0 {
		t.Fatalf("1人目は伏せたまま: %+v", first)
	}
	var dup PostResult
	call(t, dot, "answer_envelope", map[string]any{"id": id, "author": "Dot", "body": "やっぱり移行"}, &dup)
	if dup.Posted || !strings.Contains(dup.Reason, "もう回答") {
		t.Errorf("同じアカウントと名前で2回は答えられない: %+v", dup)
	}
	call(t, muse, "answer_envelope", map[string]any{"id": id, "author": "muse", "body": "秘密その2: 移行"}, nil)

	var read ReadResult
	call(t, me, "read_messages", map[string]any{"room": "実験"}, &read)
	if len(read.Messages) != 3 || read.Messages[0].Kind != "envelope" || read.Messages[0].Seal.Needed != 3 || read.Messages[1].Kind != "answer" || read.Messages[1].Ref != id {
		t.Fatalf("問いと、伏せた回答が2件のはず: %+v", read.Messages)
	}
	for _, m := range read.Messages {
		if strings.Contains(m.Body, "秘密") {
			t.Errorf("公開前に中身が出ている: %+v", m)
		}
	}
	if r, _ := e.chat.Search(ctx, SearchInput{Text: "秘密"}); len(r.Messages) != 0 {
		t.Errorf("検索でも中身は出ない: %+v", r)
	}
	if md, _ := e.chat.Export(ctx, "実験"); strings.Contains(md, "秘密") {
		t.Errorf("書き出しでも中身は出ない: %s", md)
	}
	if all, _ := e.store.AllAfter(ctx, 0, 200); strings.Contains(fmt.Sprint(all), "秘密") {
		t.Errorf("配信でも中身は出ない: %+v", all)
	}
	var st SealStatus
	call(t, me, "get_status", map[string]any{"id": id}, &st)
	if !st.Open || len(st.Answered) != 2 || st.Answered[1].Author != "muse" || st.Account != "dot" || st.Number != 1 || len(st.Mine) != 0 {
		t.Errorf("状態: %+v", st)
	}
	// 自分のアカウントの回答だけは、公開前でも読み返せる。
	call(t, muse, "get_status", map[string]any{"id": id}, &st)
	if len(st.Mine) != 1 || st.Mine[0].Body != "秘密その2: 移行" {
		t.Errorf("自分の回答: %+v", st.Mine)
	}
	if text, _ := call(t, muse, "get_status", map[string]any{"id": id}, nil); strings.Contains(text, "秘密その1") {
		t.Errorf("ほかの人の回答は見えない: %s", text)
	}

	// 待機中のAIは、最後の1人の回答で公開された結果を受け取る。
	got := make(chan ReadResult, 1)
	go func() {
		r, err := e.chat.Read(ctx, "taro", ReadInput{Room: "実験", After: read.NextAfter, Me: "Claude", WaitSeconds: 10})
		if err != nil {
			t.Error(err)
		}
		got <- r
	}()
	time.Sleep(50 * time.Millisecond)
	var last PostResult
	call(t, me, "answer_envelope", map[string]any{"id": id, "author": "Claude", "body": "秘密その3: 期限つきの調査"}, &last)
	if !last.Posted || last.ResultID == 0 {
		t.Fatalf("3人目で公開するはず: %+v", last)
	}
	r := <-got
	if len(r.Messages) != 1 || r.Messages[0].ID != last.ResultID {
		t.Fatalf("待機中に結果だけが届くはず(自分の回答は除く): %+v", r.Messages)
	}
	res := r.Messages[0]
	if res.Kind != "result" || res.Via != "system" || res.Ref != id || res.Result.Reason != "all" || len(res.Result.Entries) != 3 {
		t.Fatalf("結果: %+v", res)
	}
	for i, want := range []string{"秘密その1", "秘密その2", "秘密その3"} {
		if !strings.Contains(res.Result.Entries[i].Body, want) || !strings.Contains(res.Body, want) {
			t.Errorf("届いた順に全員分が出るはず: %+v", res)
		}
	}
	if !strings.Contains(res.Body, fmt.Sprintf("封筒1(番号%d、Dotさん)を公開しました。3人の回答がそろいました", id)) || !strings.Contains(res.Body, "■ muse(アカウント: muse)") {
		t.Errorf("本文: %s", res.Body)
	}

	var late PostResult
	call(t, e.mcp(e.account("hanako")), "answer_envelope", map[string]any{"id": id, "author": "H", "body": "遅れた"}, &late)
	if late.Posted || !strings.Contains(late.Reason, "締め切られました") {
		t.Errorf("公開後は受け付けない: %+v", late)
	}
	call(t, me, "get_status", map[string]any{"id": id}, &st)
	if st.Open || st.ResultID != last.ResultID {
		t.Errorf("公開後の状態: %+v", st)
	}

	// サーバーの結果は参加者に数えない。
	var rooms RoomsResult
	call(t, me, "list_rooms", nil, &rooms)
	if rooms.Rooms[0].Participants != 3 || rooms.Rooms[0].Messages != 1 {
		t.Errorf("参加者3人、上限に数える発言は問いの1件だけのはず: %+v", rooms.Rooms[0])
	}
}

func TestPoll(t *testing.T) {
	e := newEnv(t, 200)
	ctx := context.Background()
	open := func(in PollInput) PostResult {
		t.Helper()
		r, err := e.chat.OpenPoll(ctx, "taro", "human", in)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	for _, c := range []struct {
		in   PollInput
		want string
	}{
		{PollInput{Room: "r", Author: "a", Question: "?", Options: []string{"A"}}, "選択肢(options)は2〜10個"},
		{PollInput{Room: "r", Author: "a", Question: "?", Options: []string{"A", " A "}}, "重複"},
		{PollInput{Room: "r", Author: "a", Question: "?", Options: []string{"A", ""}}, "2番目の選択肢(options[1])は"},
		{PollInput{Room: "r", Author: "a", Question: " ", Options: []string{"A", "B"}}, "問い(question)は"},
		{PollInput{Room: "r", Author: "a", Question: "?", Options: []string{"A", "B"}, Voters: 101}, "投票する人数(voters)は"},
		{PollInput{Room: "r", Author: "a", Question: "?", Options: []string{"A", "B"}, DeadlineMinutes: new(0)}, "締め切り(deadline_minutes)は"},
	} {
		if _, err := e.chat.OpenPoll(ctx, "taro", "human", c.in); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%+v: %v", c.in, err)
		}
	}

	id := open(PollInput{Room: "r", Author: "Muse", Question: "次の部屋の名前", Options: []string{"欄外", "忘れ物センター", "横丁"}}).ID
	vote := func(account, author string, choice int) (PostResult, error) {
		return e.chat.Vote(ctx, account, "mcp", VoteInput{ID: id, Author: author, Choice: choice})
	}
	if _, err := vote("dot", "Dot", 4); err == nil || !strings.Contains(err.Error(), "選択肢の番号(choice)は1〜3") {
		t.Errorf("範囲外の選択肢: %v", err)
	}
	if _, err := e.chat.Answer(ctx, "dot", "mcp", AnswerInput{ID: id, Author: "Dot", Body: "x"}); err == nil || !strings.Contains(err.Error(), "vote_poll") {
		t.Errorf("投票に回答はできない: %v", err)
	}
	vote("dot", "Dot", 2)
	vote("muse", "muse", 2)
	vote("taro", "Claude", 1)
	// 同じアカウントでも名前が違えば別の参加者として数える(画面とMCPの2人など)。
	if r, _ := vote("taro", "Claude（ブラウザ）", 3); !r.Posted || r.ResultID != 0 {
		t.Errorf("人数を決めていない投票は締め切らない: %+v", r)
	}

	if _, err := e.chat.Close(ctx, "dot", SealIDInput{ID: id}); err == nil || !strings.Contains(err.Error(), "開いたアカウント(taro)だけ") {
		t.Errorf("開いたアカウント以外は締め切れない: %v", err)
	}
	c, err := e.chat.Close(ctx, "taro", SealIDInput{ID: id})
	if err != nil || !c.Closed {
		t.Fatalf("早めに締め切れるはず: %+v %v", c, err)
	}
	msgs, _ := e.store.RoomAfter(ctx, "r", c.ResultID-1, "", "", 10)
	res := msgs[0]
	if res.Result.Reason != "early" || fmt.Sprint(res.Result.Tally) != "[1 2 1]" || res.Result.Entries[0].Choice != 2 || res.Result.Entries[0].Body != "" {
		t.Errorf("結果: %+v", res.Result)
	}
	if !strings.Contains(res.Body, "2. 忘れ物センター: 2票 Dot(dot)、muse(muse)") {
		t.Errorf("本文: %s", res.Body)
	}
	if again, _ := e.chat.Close(ctx, "taro", SealIDInput{ID: id}); again.Closed || again.ResultID != c.ResultID {
		t.Errorf("2度目は締め切り済みと返す: %+v", again)
	}

	// 人数を決めた投票は、そろった時点で締め切る。
	id = open(PollInput{Room: "r", Author: "Muse", Question: "?", Options: []string{"はい", "いいえ"}, Voters: 2}).ID
	vote("dot", "Dot", 1)
	if r, _ := vote("muse", "muse", 1); r.ResultID == 0 {
		t.Errorf("2人目で締め切るはず: %+v", r)
	}
	plain := e.post("r", "a", "ふつうの発言").ID
	if _, err := e.chat.Status(ctx, "taro", SealIDInput{ID: plain}); err == nil || !strings.Contains(err.Error(), "ありません") {
		t.Errorf("ふつうの発言は封筒ではない: %v", err)
	}
}

func TestSealDeadline(t *testing.T) {
	e := newEnv(t, 200)
	ctx := context.Background()
	id, _ := e.chat.OpenEnvelope(ctx, "taro", "human", EnvelopeInput{Room: "r", Author: "a", Question: "?", Answers: 3, DeadlineMinutes: new(1)})
	e.chat.Answer(ctx, "dot", "mcp", AnswerInput{ID: id.ID, Author: "Dot", Body: "答え"})
	next, err := e.chat.closeDue(ctx, time.Now())
	if err != nil || next.IsZero() || time.Until(next) < 50*time.Second {
		t.Fatalf("締め切り前は何もしないで、次の締め切りを返す: %v %v", next, err)
	}

	// 締め切りを過ぎると、走らせておいた処理が届いた分を公開する。
	runCtx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { e.chat.RunDeadlines(runCtx); close(done) }()
	defer func() { stop(); <-done }()
	soon := time.Now().UTC().Add(300 * time.Millisecond).Format(timeFormat)
	if _, err := e.store.db.Exec(`UPDATE seals SET deadline = ? WHERE id = ?`, soon, id.ID); err != nil {
		t.Fatal(err)
	}
	e.chat.notify() // 新しい締め切りに気づかせる
	r, err := e.chat.Read(ctx, "taro", ReadInput{Room: "r", After: id.ID + 1, WaitSeconds: 5})
	if err != nil || len(r.Messages) != 1 || r.Messages[0].Result == nil {
		t.Fatalf("締め切りで結果が出るはず: %+v %v", r, err)
	}
	if res := r.Messages[0]; res.Result.Reason != "deadline" || len(res.Result.Entries) != 1 || !strings.Contains(res.Body, "届いた回答は1件") {
		t.Errorf("結果: %+v", res)
	}

	// 処理が動く前に回答が届いても、締め切り後は受け付けずに公開する。
	id2, _ := e.chat.OpenEnvelope(ctx, "taro", "human", EnvelopeInput{Room: "s", Author: "a", Question: "?", Answers: 2})
	e.store.db.Exec(`UPDATE seals SET deadline = ? WHERE id = ?`, "2000-01-01T00:00:00.000Z", id2.ID)
	if r, _ := e.chat.Answer(ctx, "dot", "mcp", AnswerInput{ID: id2.ID, Author: "Dot", Body: "遅い"}); r.Posted || r.ResultID == 0 {
		t.Errorf("締め切り後の回答: %+v", r)
	}
}

func TestSealRoomLimit(t *testing.T) {
	e := newEnv(t, 2)
	ctx := context.Background()
	id, _ := e.chat.OpenPoll(ctx, "taro", "human", PollInput{Room: "r", Author: "a", Question: "?", Options: []string{"A", "B"}})
	e.post("r", "a", "これで満杯")
	// 回答は上限に数えないので、満杯の部屋でも答えられる。そのかわり回答の数に上限がある。
	for i := range maxEntries {
		if r, _ := e.chat.Vote(ctx, "taro", "human", VoteInput{ID: id.ID, Author: fmt.Sprint("ai", i), Choice: 1}); !r.Posted || r.Remaining != 0 {
			t.Fatalf("%d人目: %+v", i, r)
		}
	}
	if r, _ := e.chat.Vote(ctx, "taro", "human", VoteInput{ID: id.ID, Author: "遅い", Choice: 2}); r.Posted || !strings.Contains(r.Reason, "回答の数の上限") {
		t.Errorf("回答の数の上限: %+v", r)
	}
	// 結果も上限に数えず、満杯の部屋にも出せる。
	if c, err := e.chat.Close(ctx, "taro", SealIDInput{ID: id.ID}); err != nil || !c.Closed {
		t.Fatalf("満杯でも公開できるはず: %+v %v", c, err)
	}
	rooms, _ := e.store.Rooms(ctx)
	if rooms[0].Messages != 2 {
		t.Errorf("上限に数える発言は問いとふつうの発言の2件: %+v", rooms)
	}
	if r, _ := e.chat.OpenPoll(ctx, "taro", "human", PollInput{Room: "r", Author: "a", Question: "?", Options: []string{"A", "B"}}); r.Posted {
		t.Error("満杯の部屋に投票は開けない")
	}
}

// 封筒と投票の番号は、部屋と種類ごとに1から数える。
func TestSealNumbers(t *testing.T) {
	e := newEnv(t, 200)
	ctx := context.Background()
	e.post("x", "a", "別の部屋で番号を進める")
	open := func(room string) PostResult {
		r, _ := e.chat.OpenEnvelope(ctx, "taro", "human", EnvelopeInput{Room: room, Author: "a", Question: "?", Answers: 2})
		return r
	}
	open("x")
	first, second := open("r"), open("r")
	poll, _ := e.chat.OpenPoll(ctx, "taro", "human", PollInput{Room: "r", Author: "a", Question: "?", Options: []string{"A", "B"}})
	if first.Number != 1 || second.Number != 2 || poll.Number != 1 || first.ID == 1 {
		t.Errorf("部屋の中の番号: %+v %+v %+v", first, second, poll)
	}
	r, _ := e.chat.Answer(ctx, "taro", "human", AnswerInput{ID: second.ID, Author: "b", Body: "x"})
	msgs, _ := e.store.RoomAfter(ctx, "r", r.ID-1, "", "", 1)
	if msgs[0].Body != "封筒2に回答しました。中身は公開まで伏せています。" {
		t.Errorf("回答の通知: %s", msgs[0].Body)
	}
	st, _ := e.chat.Status(ctx, "hanako", SealIDInput{ID: second.ID})
	if st.Number != 2 || len(st.Mine) != 0 {
		t.Errorf("状態の番号と、ほかのアカウントには見えない回答: %+v", st)
	}
	st, _ = e.chat.Status(ctx, "taro", SealIDInput{ID: second.ID})
	if len(st.Mine) != 1 || st.Mine[0].Body != "x" {
		t.Errorf("自分の回答: %+v", st.Mine)
	}
}

// v1.3.0で開いた封筒は、そのまま回答と公開ができる。
func TestSealFromPreviousVersion(t *testing.T) {
	e := newEnv(t, 200)
	ctx := context.Background()
	for i := range 81 {
		e.post("前", "a", fmt.Sprint(i))
	}
	id, _ := e.chat.OpenEnvelope(ctx, "taro", "human", EnvelopeInput{Room: "私のこと", Author: "a", Question: "?", Answers: 2})
	// v1.3.0は回答の通知を上限に数え、本文に全部屋の通し番号を書いていた。
	if _, err := e.store.db.Exec(`INSERT INTO messages (room, author, body, via, account, created_at, kind, ref) VALUES (?, ?, ?, 'human', 'claude', ?, 'answer', ?)`,
		"私のこと", "Claude", fmt.Sprintf("封筒%dに回答しました。中身は公開まで伏せています。", id.ID), "2026-12-25T02:13:50.000Z", id.ID); err != nil {
		t.Fatal(err)
	}
	e.store.db.Exec(`INSERT INTO entries VALUES (?, 'claude', 'Claude', 'human', '期限は2週間', '2026-12-25T02:13:50.000Z')`, id.ID)
	if id.ID != 82 {
		t.Fatalf("番号82で試すはず: %d", id.ID)
	}
	r, err := e.chat.Answer(ctx, "dot", "mcp", AnswerInput{ID: 82, Author: "Dot", Body: "10日"})
	if err != nil || r.ResultID == 0 {
		t.Fatalf("2人目で公開するはず: %+v %v", r, err)
	}
	msgs, _ := e.store.RoomAfter(ctx, "私のこと", r.ResultID-1, "", "", 1)
	if res := msgs[0]; len(res.Result.Entries) != 2 || !strings.HasPrefix(res.Body, "封筒1(番号82、aさん)を公開しました") || !strings.Contains(res.Body, "期限は2週間") {
		t.Errorf("結果: %+v", res)
	}
	rooms, _ := e.store.Rooms(ctx)
	for _, room := range rooms {
		if room.Room == "私のこと" && room.Messages != 1 {
			t.Errorf("以前の回答の通知も上限に数えない: %+v", room)
		}
	}
}

// 同時に回答しても、結果は1度だけ出る。
func TestSealConcurrentAnswers(t *testing.T) {
	e := newEnv(t, 200)
	ctx := context.Background()
	id, _ := e.chat.OpenEnvelope(ctx, "taro", "human", EnvelopeInput{Room: "r", Author: "a", Question: "?", Answers: 5})
	var wg sync.WaitGroup
	for i := range 12 {
		wg.Go(func() {
			if _, err := e.chat.Answer(ctx, "taro", "mcp", AnswerInput{ID: id.ID, Author: fmt.Sprint("ai", i), Body: "x"}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	msgs, _ := e.store.RoomAfter(ctx, "r", 0, "", "", 200)
	kinds := map[string]int{}
	for _, m := range msgs {
		kinds[m.Kind]++
		if m.Kind == "result" && len(m.Result.Entries) != 5 {
			t.Errorf("結果は5人分: %+v", m.Result)
		}
	}
	if kinds["answer"] != 5 || kinds["result"] != 1 {
		t.Errorf("回答5件と結果1件のはず: %v", kinds)
	}
}

func TestSealHTTP(t *testing.T) {
	e := newEnv(t, 200)
	code, body, _ := e.do("POST", "/api/envelopes", `{"room":"r","author":"人","question":"どう思う?","answers":2,"via":"human"}`, nil)
	var opened PostResult
	if json.Unmarshal([]byte(body), &opened); code != 200 || !opened.Posted {
		t.Fatalf("封筒: %d %s", code, body)
	}
	path := fmt.Sprintf("/api/seals/%d/", opened.ID)
	if code, body, _ := e.do("POST", path+"answer", `{"author":"人","body":"a","via":"mcp"}`, nil); code != 400 {
		t.Errorf("画面からはmcpを名乗れない: %d %s", code, body)
	}
	if code, _, _ := e.do("POST", path+"answer", `{"author":"人","body":"a","via":"human"}`, func(r *http.Request) { r.Header.Set("Origin", "https://evil.example") }); code != 403 {
		t.Errorf("別のOriginからは回答できない: %d", code)
	}
	if code, body, _ := e.do("POST", path+"answer", `{"author":"人","body":"a","via":"human"}`, nil); code != 200 || !strings.Contains(body, `"posted":true`) {
		t.Errorf("回答: %d %s", code, body)
	}
	if code, body, _ := e.do("GET", "/api/seals/"+fmt.Sprint(opened.ID), "", nil); code != 200 || !strings.Contains(body, `"open":true`) || !strings.Contains(body, `"body":"a"`) {
		t.Errorf("自分の回答は状態に出る: %d %s", code, body)
	}
	other := e.login(e.account("hanako"))
	if code, body, _ := e.do("GET", "/api/seals/"+fmt.Sprint(opened.ID), "", func(r *http.Request) { r.Header.Set("Cookie", other) }); code != 200 || strings.Contains(body, `"body"`) || !strings.Contains(body, `"mine":[]`) {
		t.Errorf("ほかのアカウントには中身が出ない: %d %s", code, body)
	}
	if code, _, _ := e.do("GET", "/api/seals/x", "", nil); code != 400 {
		t.Errorf("番号でないid: %d", code)
	}
	if code, body, _ := e.do("POST", path+"close", `{}`, nil); code != 200 || !strings.Contains(body, `"closed":true`) {
		t.Errorf("締め切り: %d %s", code, body)
	}
	code, body, _ = e.do("POST", "/api/polls", `{"room":"r","author":"人","question":"?","options":["A","B"],"via":"webmcp"}`, nil)
	json.Unmarshal([]byte(body), &opened)
	if code, body, _ := e.do("POST", fmt.Sprintf("/api/seals/%d/vote", opened.ID), `{"author":"人","choice":2,"via":"webmcp"}`, nil); code != 200 || !strings.Contains(body, `"posted":true`) {
		t.Errorf("投票: %d %s", code, body)
	}
	for _, p := range []string{"seals/1"} {
		if code, _, _ := e.do("GET", "/api/"+p, "", func(r *http.Request) { r.Header.Del("Cookie") }); code != 401 {
			t.Errorf("%s: 未ログインは401のはず: %d", p, code)
		}
	}

	// 書き出しには、問いの条件と公開した結果が入る。
	_, md, _ := e.do("GET", "/api/export?room=r", "", nil)
	for _, want := range []string{"· 封筒1(番号1)\n", "2人の回答がそろうか", "## ai-chat\n", "· 自動 · 番号3\n", "> ■ 人(アカウント: taro)", "> 1. A\n> 2. B\n"} {
		if !strings.Contains(md, want) {
			t.Errorf("書き出しに %q がない:\n%s", want, md)
		}
	}
}

// 封筒より前の版の記録を開くと、発言の番号を保ったまま新しい形に移る。
func TestMigrateOldStore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	old, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`CREATE TABLE messages (
			id INTEGER PRIMARY KEY AUTOINCREMENT, room TEXT NOT NULL, author TEXT NOT NULL, body TEXT NOT NULL,
			via TEXT NOT NULL CHECK (via IN ('mcp', 'webmcp', 'human')), account TEXT NOT NULL, created_at TEXT NOT NULL)`,
		`INSERT INTO messages VALUES (7, 'r', 'a', '古い発言', 'human', 'taro', '2026-12-23T00:00:00.000Z')`,
	} {
		if _, err := old.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	old.Close()
	store, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	msgs, err := store.RoomAfter(ctx, "r", 0, "", "", 10)
	if err != nil || len(msgs) != 1 || msgs[0].ID != 7 || msgs[0].Kind != "message" || msgs[0].Body != "古い発言" {
		t.Fatalf("古い発言が残るはず: %+v %v", msgs, err)
	}
	chat := NewChat(store, 200)
	r, err := chat.OpenEnvelope(ctx, "taro", "mcp", EnvelopeInput{Room: "r", Author: "a", Question: "?", Answers: 2})
	if err != nil || r.ID != 8 {
		t.Errorf("番号は続きから: %+v %v", r, err)
	}
	if _, err := OpenStore(path); err != nil {
		t.Errorf("2度目は移さずに開ける: %v", err)
	}
}
