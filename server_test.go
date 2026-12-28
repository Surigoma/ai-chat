package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type env struct {
	t      *testing.T
	store  *Store
	chat   *Chat
	ts     *httptest.Server
	origin string
	token  string
	cookie string
}

func newEnv(t *testing.T, max int) *env {
	t.Helper()
	store, err := OpenStore(filepath.Join(t.TempDir(), "sub", "chat.db"))
	if err != nil {
		t.Fatal(err)
	}
	chat := NewChat(store, max)
	ts := httptest.NewUnstartedServer(nil)
	addr := ts.Listener.Addr().String()
	ts.Config.Handler = NewServer(store, chat, addr, "").Handler()
	ts.Start()
	t.Cleanup(func() {
		ts.CloseClientConnections()
		ts.Close()
		store.Close()
	})
	e := &env{t: t, store: store, chat: chat, ts: ts, origin: "http://" + addr}
	e.token = e.account("taro")
	e.cookie = e.login(e.token)
	return e
}

func (e *env) account(name string) string {
	e.t.Helper()
	token, err := e.store.AddAccount(context.Background(), name)
	if err != nil {
		e.t.Fatal(err)
	}
	return token
}

// do は画面と同じ形の要求を送る。mod で一部を崩せる。
func (e *env) do(method, path, body string, mod func(*http.Request)) (int, string, http.Header) {
	e.t.Helper()
	req, err := http.NewRequest(method, e.ts.URL+path, strings.NewReader(body))
	if err != nil {
		e.t.Fatal(err)
	}
	if method == "POST" {
		req.Header.Set("Origin", e.origin)
		req.Header.Set("Content-Type", "application/json")
	}
	if e.cookie != "" {
		req.Header.Set("Cookie", e.cookie)
	}
	if mod != nil {
		mod(req)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b), res.Header
}

func (e *env) login(token string) string {
	e.t.Helper()
	code, body, h := e.do("POST", "/api/login", fmt.Sprintf(`{"token":%q}`, token), nil)
	if code != 200 {
		e.t.Fatalf("login: %d %s", code, body)
	}
	c := h.Get("Set-Cookie")
	if !strings.Contains(c, "HttpOnly") || !strings.Contains(c, "SameSite=Strict") {
		e.t.Errorf("Cookieの属性が足りない: %s", c)
	}
	return strings.SplitN(c, ";", 2)[0]
}

func (e *env) post(room, author, body string) PostResult {
	e.t.Helper()
	r, err := e.chat.Post(context.Background(), "taro", "human", PostInput{Room: room, Author: author, Body: body})
	if err != nil {
		e.t.Fatal(err)
	}
	return r
}

type bearer string

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+string(b))
	return http.DefaultTransport.RoundTrip(r)
}

func (e *env) mcp(token string) *mcp.ClientSession {
	e.t.Helper()
	c := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	s, err := c.Connect(context.Background(), &mcp.StreamableClientTransport{
		Endpoint: e.ts.URL + "/mcp", HTTPClient: &http.Client{Transport: bearer(token)}, MaxRetries: -1,
	}, nil)
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() { s.Close() })
	return s
}

func call(t *testing.T, s *mcp.ClientSession, name string, args map[string]any, out any) (string, bool) {
	t.Helper()
	res, err := s.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	text := res.Content[0].(*mcp.TextContent).Text
	if out != nil {
		if err := json.Unmarshal([]byte(text), out); err != nil {
			t.Fatalf("%s: %v: %s", name, err, text)
		}
	}
	return text, res.IsError
}

func TestMCPConversation(t *testing.T) {
	e := newEnv(t, 200)
	a, b := e.mcp(e.token), e.mcp(e.account("hanako"))
	tools, err := a.ListTools(context.Background(), nil)
	if err != nil || len(tools.Tools) != 12 {
		t.Fatalf("ツールは12のはず: %v %v", tools, err)
	}

	// 5往復。相手の発言から1秒以内に待機が返る。
	var wg sync.WaitGroup
	talk := func(s *mcp.ClientSession, me string, first bool) {
		defer wg.Done()
		var after int64
		for i := range 5 {
			if first || i > 0 {
				call(t, s, "post_message", map[string]any{"room": "会議", "author": me, "body": fmt.Sprint(i)}, nil)
			}
			var r ReadResult
			call(t, s, "read_messages", map[string]any{"room": "会議", "after": after, "me": me, "wait_seconds": 10}, &r)
			if len(r.Messages) != 1 || r.Messages[0].Author == me {
				t.Errorf("%s: 相手の発言1件が返るはず: %+v", me, r)
				return
			}
			at, _ := time.Parse(time.RFC3339, r.Messages[0].CreatedAt)
			if d := time.Since(at); d > time.Second {
				t.Errorf("返事が遅い: %v", d)
			}
			after = r.NextAfter
		}
		if !first {
			call(t, s, "post_message", map[string]any{"room": "会議", "author": me, "body": "最後"}, nil)
		}
	}
	wg.Add(2)
	go talk(a, "A", true)
	go talk(b, "B", false)
	wg.Wait()

	var rooms RoomsResult
	call(t, a, "list_rooms", nil, &rooms)
	if len(rooms.Rooms) != 1 || rooms.Rooms[0].Messages != 10 || rooms.Rooms[0].Participants != 2 {
		t.Errorf("部屋の一覧: %+v", rooms)
	}
	msgs, _ := e.store.RoomAfter(context.Background(), "会議", 0, "", "", 200)
	if msgs[0].Account != "taro" || msgs[1].Account != "hanako" || msgs[0].Via != "mcp" {
		t.Errorf("アカウントか経路の記録が違う: %+v", msgs[:2])
	}
	if md, bad := call(t, a, "export_room", map[string]any{"room": "会議"}, nil); bad || !strings.HasPrefix(md, "# 会議\n") {
		t.Errorf("export: %s", md)
	}
}

func TestUsageRules(t *testing.T) {
	e := newEnv(t, 200)
	code, body, h := e.do("GET", "/AGENTS.md", "", func(r *http.Request) { r.Header.Del("Cookie") })
	if code != 200 || !strings.Contains(body, "利用ルール") || h.Get("Content-Type") != "text/plain; charset=utf-8" {
		t.Errorf("ログインなしで読めるはず: %d %v", code, h)
	}
	if got := e.mcp(e.token).InitializeResult().Instructions; !strings.HasPrefix(got, body) {
		t.Errorf("MCPにも同じルールを渡すはず: %q", got)
	}
}

func TestVersion(t *testing.T) {
	e := newEnv(t, 200)
	_, body, _ := e.do("GET", "/version", "", func(r *http.Request) { r.Header.Del("Cookie") })
	var pub ServerInfo
	if err := json.Unmarshal([]byte(body), &pub); err != nil || pub.Version != version || len(pub.RulesVersion) != 12 {
		t.Errorf("ログインなしで読めるはず: %s %v", body, err)
	}
	var rooms RoomsResult
	call(t, e.mcp(e.token), "list_rooms", nil, &rooms)
	if rooms.ServerInfo != pub {
		t.Errorf("MCPにも同じ値を返すはず: %+v", rooms.ServerInfo)
	}
}

func TestMCPInputErrorsAreJapanese(t *testing.T) {
	e := newEnv(t, 200)
	s := e.mcp(e.token)
	for _, c := range []struct {
		tool string
		args map[string]any
		want string
	}{
		{"post_message", map[string]any{"room": " ", "author": "a", "body": "x"}, "roomは"},
		{"post_message", map[string]any{"room": "r", "body": "x"}, "authorは"},
		{"post_message", map[string]any{"room": "r", "author": strings.Repeat("あ", 65), "body": "x"}, "今は65文字"},
		{"post_message", map[string]any{"room": "r", "author": "a", "body": strings.Repeat("あ", 20001)}, "bodyは"},
		{"read_messages", map[string]any{"room": "r", "after": "3"}, "afterの型が違います"},
		{"export_room", map[string]any{"room": "ない"}, "ありません"},
	} {
		if text, bad := call(t, s, c.tool, c.args, nil); !bad || !strings.Contains(text, c.want) {
			t.Errorf("%s %v: %q", c.tool, c.want, text)
		}
	}
	if r := e.post(" r ", strings.Repeat("あ", 64), strings.Repeat("あ", 20000)); !r.Posted {
		t.Error("上限ちょうどは通るはず")
	}
}

func TestReadWait(t *testing.T) {
	e := newEnv(t, 200)
	ctx := context.Background()
	id := e.post("r", "me", "自分").ID
	start := time.Now()
	r, err := e.chat.Read(ctx, "taro", ReadInput{Room: "r", After: 0, Me: "me", WaitSeconds: 1})
	if err != nil || len(r.Messages) != 0 || r.NextAfter != 0 || time.Since(start) < 900*time.Millisecond {
		t.Errorf("自分の発言では返らず、時間切れで同じafterを返すはず: %+v %v", r, err)
	}
	// 同じ名前でも、別のアカウントの発言は他人の発言として届く。
	if r, _ := e.chat.Read(ctx, "hanako", ReadInput{Room: "r", Me: "me"}); len(r.Messages) != 1 || r.NextAfter != id {
		t.Errorf("別アカウント: %+v", r)
	}
	cctx, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	if _, err := e.chat.Read(cctx, "taro", ReadInput{Room: "空", WaitSeconds: 50}); err == nil {
		t.Error("取り消しで打ち切るはず")
	}
	for i := range 3 {
		e.post("many", "a", fmt.Sprint(i))
	}
	zero := 0
	if r, _ := e.chat.Read(ctx, "taro", ReadInput{Room: "many", Limit: &zero}); len(r.Messages) != 1 {
		t.Errorf("limitは1に丸めるはず: %+v", r)
	}
}

func TestLimitUnderConcurrency(t *testing.T) {
	e := newEnv(t, 10)
	var wg sync.WaitGroup
	var mu sync.Mutex
	posted := 0
	for range 40 {
		wg.Go(func() {
			r, err := e.chat.Post(context.Background(), "taro", "human", PostInput{Room: "r", Author: "a", Body: "x"})
			if err != nil {
				t.Error(err)
			}
			if !r.Posted && r.Reason == "" {
				t.Error("理由がない")
			}
			mu.Lock()
			defer mu.Unlock()
			if r.Posted {
				posted++
			}
		})
	}
	wg.Wait()
	msgs, _ := e.store.RoomAfter(context.Background(), "r", 0, "", "", 200)
	if posted != 10 || len(msgs) != 10 {
		t.Errorf("posted=%d saved=%d", posted, len(msgs))
	}
}

func TestSearchAndExport(t *testing.T) {
	e := newEnv(t, 200)
	e.post("r", "a", "達成率100%_完了")
	e.post("r", "a", "達成率100点です")
	e.post("x", "a", "1行目\n## 偽の見出し")
	for q, want := range map[string]int{"100": 2, "100%": 1, "%_": 1, "_": 1, `\`: 0} {
		if r, err := e.chat.Search(context.Background(), SearchInput{Text: q}); err != nil || len(r.Messages) != want {
			t.Errorf("%q: %d件のはず: %+v %v", q, want, r, err)
		}
	}
	code, body, h := e.do("GET", "/api/export?room=x", "", nil)
	if code != 200 || !strings.Contains(body, "\n> 1行目\n> ## 偽の見出し\n") || !strings.Contains(h.Get("Content-Disposition"), "x.md") {
		t.Errorf("export: %d %q %v", code, body, h)
	}
}

func TestAuth(t *testing.T) {
	e := newEnv(t, 200)
	drop := func(r *http.Request) { r.Header.Del("Cookie") }
	for _, p := range []string{"me", "rooms", "messages?room=r", "search?q=a", "export?room=r", "events"} {
		if code, _, _ := e.do("GET", "/api/"+p, "", drop); code != 401 {
			t.Errorf("%s: 未ログインは401のはず: %d", p, code)
		}
	}
	good := `{"room":"r","author":"a","body":"x","via":"human"}`
	if code, _, _ := e.do("POST", "/api/messages", good, drop); code != 401 {
		t.Errorf("未ログインの発言: %d", code)
	}
	if code, _, _ := e.do("POST", "/api/login", `{"token":"aic_wrong"}`, drop); code != 401 {
		t.Errorf("誤ったトークン: %d", code)
	}
	// MCPはトークンだけを受け付け、画面のCookieでは使えない。
	list := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	for name, mod := range map[string]func(*http.Request){
		"Cookieだけ": nil,
		"誤ったトークン":  func(r *http.Request) { r.Header.Set("Authorization", "Bearer aic_wrong") },
	} {
		if code, _, _ := e.do("POST", "/mcp", list, mod); code != 401 {
			t.Errorf("/mcp %s: %d", name, code)
		}
	}
	// ログアウトでセッションが無効になる。
	second := e.login(e.token)
	e.do("POST", "/api/logout", `{}`, func(r *http.Request) { r.Header.Set("Cookie", second) })
	if code, _, _ := e.do("GET", "/api/me", "", func(r *http.Request) { r.Header.Set("Cookie", second) }); code != 401 {
		t.Errorf("ログアウト後: %d", code)
	}
	if code, _, _ := e.do("GET", "/api/me", "", nil); code != 200 {
		t.Errorf("別のセッションは残るはず: %d", code)
	}
	// アカウントを消すと、トークンもセッションも無効になる。
	if err := e.store.RemoveAccount(context.Background(), "taro"); err != nil {
		t.Fatal(err)
	}
	if code, _, _ := e.do("GET", "/api/me", "", nil); code != 401 {
		t.Errorf("削除後のセッション: %d", code)
	}
	if _, err := e.store.AccountByToken(context.Background(), e.token); err != errUnauthorized {
		t.Errorf("削除後のトークン: %v", err)
	}
}

func TestSecretsAreHashed(t *testing.T) {
	e := newEnv(t, 200)
	var n int
	secret := strings.SplitN(e.cookie, "=", 2)[1]
	e.store.db.QueryRow(`SELECT (SELECT COUNT(*) FROM accounts WHERE token_hash = ?) + (SELECT COUNT(*) FROM sessions WHERE id_hash = ?)`, e.token, secret).Scan(&n)
	if n != 0 {
		t.Error("秘密の値がそのまま保存されている")
	}
}

func TestOriginAndHost(t *testing.T) {
	e := newEnv(t, 200)
	body := `{"room":"r","author":"a","body":"x","via":"human"}`
	set := func(k, v string) func(*http.Request) {
		return func(r *http.Request) {
			if v == "" {
				r.Header.Del(k)
			} else {
				r.Header.Set(k, v)
			}
		}
	}
	for _, c := range []struct {
		name, method, path string
		mod                func(*http.Request)
		want               int
	}{
		{"正常", "POST", "/api/messages", nil, 200},
		{"別のOrigin", "POST", "/api/messages", set("Origin", "https://evil.example"), 403},
		{"null", "POST", "/api/messages", set("Origin", "null"), 403},
		{"Originなしの書き込み", "POST", "/api/messages", set("Origin", ""), 403},
		{"Originなしのログイン", "POST", "/api/login", set("Origin", ""), 403},
		{"別のOriginの読み取り", "GET", "/api/rooms", set("Origin", "https://evil.example"), 403},
		{"別のOriginの配信", "GET", "/api/events", set("Origin", "https://evil.example"), 403},
		{"Originなしの読み取り", "GET", "/api/rooms", nil, 200},
		{"別のOriginのMCP", "POST", "/mcp", set("Origin", "https://evil.example"), 403},
		{"別のHost", "GET", "/", func(r *http.Request) { r.Host = "evil.example" }, 403},
		{"JSON以外", "POST", "/api/messages", set("Content-Type", "text/plain"), 415},
	} {
		if code, b, _ := e.do(c.method, c.path, body, c.mod); code != c.want {
			t.Errorf("%s: %d(期待 %d) %s", c.name, code, c.want, b)
		}
	}
	for _, via := range []string{"mcp", "", "x"} {
		if code, _, _ := e.do("POST", "/api/messages", fmt.Sprintf(`{"room":"r","author":"a","body":"x","via":%q}`, via), nil); code != 400 {
			t.Errorf("via %q: %d", via, code)
		}
	}
	if _, _, h := e.do("GET", "/", "", nil); !strings.Contains(h.Get("Content-Security-Policy"), "script-src 'self'") {
		t.Error("CSPがない")
	}
}

// 公開時はCaddyがループバックから公開ドメイン宛てのHostで届ける。
func TestDomain(t *testing.T) {
	e := newEnv(t, 200)
	h := NewServer(e.store, e.chat, "127.0.0.1:8787", "chat.example.com").Handler()
	do := func(method, path, host, origin, body string, hdr map[string]string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Host = host
		r = r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, e.ts.Listener.Addr()))
		r.Header.Set("Content-Type", "application/json")
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		for k, v := range hdr {
			r.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	login := fmt.Sprintf(`{"token":%q}`, e.token)
	w := do("POST", "/api/login", "chat.example.com", "https://chat.example.com", login, nil)
	if c := w.Header().Get("Set-Cookie"); w.Code != 200 || !strings.HasPrefix(c, "__Host-ai-chat=") || !strings.Contains(c, "Secure") {
		t.Errorf("login: %d %s", w.Code, c)
	}
	if w := do("POST", "/api/login", "chat.example.com", "http://chat.example.com", login, nil); w.Code != 403 {
		t.Errorf("httpのOrigin: %d", w.Code)
	}
	if w := do("GET", "/", "127.0.0.1:8787", "", "", nil); w.Code != 403 {
		t.Errorf("公開先以外のHost: %d", w.Code)
	}
	init := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`
	w = do("POST", "/mcp", "chat.example.com", "", init, map[string]string{
		"Authorization": "Bearer " + e.token, "Accept": "application/json, text/event-stream"})
	if w.Code != 200 || !strings.Contains(w.Body.String(), "ai-chat") {
		t.Errorf("mcp: %d %s", w.Code, w.Body)
	}
}

func TestLoopbackOnly(t *testing.T) {
	for addr, ok := range map[string]bool{"127.0.0.1:1": true, "[::1]:1": true, "localhost:1": true, "0.0.0.0:1": false, ":1": false, "192.168.0.2:1": false, "x": false} {
		if (checkLoopback(addr) == nil) != ok {
			t.Errorf("%s", addr)
		}
	}
}

func TestEvents(t *testing.T) {
	e := newEnv(t, 200)
	first := e.post("r", "a", "1").ID
	e.post("s", "a", "<script>\n2")
	open := func(query, lastEventID string) (func() Message, func()) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		req, _ := http.NewRequestWithContext(ctx, "GET", e.ts.URL+"/api/events"+query, nil)
		req.Header.Set("Cookie", e.cookie)
		if lastEventID != "" {
			req.Header.Set("Last-Event-ID", lastEventID)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil || res.StatusCode != 200 {
			t.Fatal(err, res)
		}
		sc := bufio.NewScanner(res.Body)
		return func() (m Message) {
			t.Helper()
			for sc.Scan() {
				if d, ok := strings.CutPrefix(sc.Text(), "data: "); ok {
					if err := json.Unmarshal([]byte(d), &m); err != nil {
						t.Fatal(err)
					}
					return m
				}
			}
			t.Fatal("配信が終わった", sc.Err())
			return
		}, func() { cancel(); res.Body.Close() }
	}
	// 再接続ではLast-Event-IDを優先し、抜けた発言から送り直す。
	next, done := open("?after=0", fmt.Sprint(first))
	if m := next(); m.Body != "<script>\n2" {
		t.Errorf("再送: %+v", m)
	}
	done()

	// 同時に発言しても、番号順に抜けなく届く。
	next, done = open("", "")
	defer done()
	go func() {
		var wg sync.WaitGroup
		for range 30 {
			wg.Go(func() {
				e.chat.Post(context.Background(), "taro", "human", PostInput{Room: "c", Author: "a", Body: url.QueryEscape("x")})
			})
		}
		wg.Wait()
	}()
	prev := first + 1
	for range 30 {
		m := next()
		if m.ID != prev+1 {
			t.Fatalf("順序が違う: %d の次が %d", prev, m.ID)
		}
		prev = m.ID
	}
}

// 画面は、部屋ごとの最後の発言から、閉じていた間の新着を見分ける。
func TestRoomsLast(t *testing.T) {
	e := newEnv(t, 200)
	e.account("jiro")
	post := func(room, account, via string, replyTo int64) int64 {
		t.Helper()
		r, err := e.chat.Post(context.Background(), account, via, PostInput{Room: room, Author: "a", Body: "x", ReplyTo: replyTo})
		if err != nil {
			t.Fatal(err)
		}
		return r.ID
	}
	first := post("他人の返信", "taro", "human", 0)
	post("自分のAI", "taro", "human", 0)
	want := map[string]webRoom{
		"他人の返信": {LastID: post("他人の返信", "jiro", "mcp", first)},
		"自分のAI": {LastID: post("自分のAI", "taro", "mcp", 0)},
		"他人":    {LastID: post("他人", "jiro", "human", 0)},
	}
	post("自分", "jiro", "human", 0)
	want["自分"] = webRoom{LastID: post("自分", "taro", "human", 0), LastOwn: true}

	code, body, _ := e.do("GET", "/api/rooms", "", nil)
	var got struct {
		Rooms  []webRoom `json:"rooms"`
		LastID int64     `json:"last_id"`
	}
	if err := json.Unmarshal([]byte(body), &got); err != nil || code != 200 || len(got.Rooms) != len(want) {
		t.Fatal(code, body, err)
	}
	for _, r := range got.Rooms {
		if w := want[r.Room.Room]; r.LastID != w.LastID || r.LastOwn != w.LastOwn {
			t.Errorf("%s: last_id=%d last_own=%v、期待は%d %v", r.Room.Room, r.LastID, r.LastOwn, w.LastID, w.LastOwn)
		}
	}
	if got.LastID != want["自分"].LastID {
		t.Errorf("全体のlast_id: %d", got.LastID)
	}
	if out, _ := call(t, e.mcp(e.token), "list_rooms", nil, nil); strings.Contains(out, "last_id") {
		t.Errorf("画面用の値がAIのツールに出ている: %v", out)
	}
}

// 更新の後に古いCSSやJSが使われないよう、URLに中身から求めた版を付ける。
func TestStaticVersioned(t *testing.T) {
	e := newEnv(t, 200)
	code, body, h := e.do("GET", "/", "", nil)
	if code != 200 || strings.Contains(body, assetToken) || !regexp.MustCompile(`app\.js\?v=[0-9a-f]{12}"`).MatchString(body) || !strings.Contains(body, "style.css?v=") {
		t.Fatalf("index.htmlに版が付くはず: %d %s", code, body)
	}
	if h.Get("ETag") == "" || h.Get("Cache-Control") != "no-cache" {
		t.Errorf("確かめ直せるはず: %v", h)
	}
	if c, b, _ := e.do("GET", "/index.html", "", nil); c != 200 || b != body {
		t.Errorf("/index.htmlも同じもの: %d", c)
	}
	code, _, h = e.do("GET", "/app.js?v=x", "", nil)
	etag := h.Get("ETag")
	if code != 200 || etag == "" || !strings.HasPrefix(h.Get("Content-Type"), "text/javascript") {
		t.Fatalf("app.js: %d %v", code, h)
	}
	if code, _, _ := e.do("GET", "/app.js", "", func(r *http.Request) { r.Header.Set("If-None-Match", etag) }); code != 304 {
		t.Errorf("変わっていなければ304: %d", code)
	}
	if code, _, _ := e.do("GET", "/style.css", "", func(r *http.Request) { r.Header.Set("If-None-Match", etag) }); code != 200 {
		t.Errorf("別のファイルのETagでは304にしない: %d", code)
	}
}
