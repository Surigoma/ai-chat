package main

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

//go:embed web
var webFiles embed.FS

const heartbeat = 20 * time.Second

type Server struct {
	store  *Store
	chat   *Chat
	hosts  map[string]bool // 受け付けるHost(小文字)
	origin map[string]bool // 受け付けるOrigin(小文字)
	secure bool            // HTTPSで公開しているか
}

// NewServer は、domainがあればそのHTTPSの宛先だけを、なければaddr宛てだけを受け付ける。
func NewServer(store *Store, chat *Chat, addr string, domain string) *Server {
	s := &Server{store: store, chat: chat, hosts: map[string]bool{}, origin: map[string]bool{}}
	if domain != "" {
		s.secure = true
		s.allow("https", domain)
		return s
	}
	s.allow("http", addr)
	if _, port, err := net.SplitHostPort(addr); err == nil {
		s.allow("http", "localhost:"+port)
	}
	return s
}

func (s *Server) allow(scheme, host string) {
	host = strings.ToLower(host)
	s.hosts[host] = true
	s.origin[scheme+"://"+host] = true
}

func (s *Server) Handler() http.Handler {
	static, err := fs.Sub(webFiles, "web")
	if err != nil {
		panic(err)
	}
	files, err := newStaticFiles(static)
	if err != nil {
		panic(err)
	}
	mux := http.NewServeMux()
	mux.Handle("/mcp", s.mcpHandler())
	mux.Handle("/", files)
	mux.HandleFunc("GET /AGENTS.md", func(w http.ResponseWriter, _ *http.Request) {
		// text/markdownだと、ダウンロードになるブラウザがある。
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		fmt.Fprint(w, usageRules)
	})
	mux.HandleFunc("GET /version", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, serverInfo())
	})
	mux.HandleFunc("POST /api/login", s.login)
	mux.HandleFunc("POST /api/logout", s.logout)
	mux.HandleFunc("GET /api/me", s.withAccount(s.me))
	mux.HandleFunc("GET /api/rooms", s.withAccount(s.rooms))
	mux.HandleFunc("GET /api/messages", s.withAccount(s.read))
	mux.HandleFunc("POST /api/messages", s.withAccount(s.post))
	mux.HandleFunc("POST /api/images/check", s.withAccount(s.checkImage))
	mux.HandleFunc("GET /api/images/{id}/{n}", s.withAccount(s.image))
	mux.HandleFunc("POST /api/envelopes", s.withAccount(s.openEnvelope))
	mux.HandleFunc("POST /api/polls", s.withAccount(s.openPoll))
	mux.HandleFunc("POST /api/seals/{id}/answer", s.withAccount(s.answer))
	mux.HandleFunc("POST /api/seals/{id}/vote", s.withAccount(s.vote))
	mux.HandleFunc("POST /api/seals/{id}/close", s.withAccount(s.closeSeal))
	mux.HandleFunc("GET /api/seals/{id}", s.withAccount(s.sealStatus))
	mux.HandleFunc("GET /api/search", s.withAccount(s.search))
	mux.HandleFunc("GET /api/export", s.withAccount(s.export))
	mux.HandleFunc("GET /api/events", s.withAccount(s.events))
	return s.guard(mux)
}

// guard は、認証より前にすべての要求の宛先と送信元を検査する。
func (s *Server) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' blob:; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Cache-Control", "no-cache")
		if s.secure {
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
		api := strings.HasPrefix(r.URL.Path, "/api/")
		if api {
			h.Set("Cache-Control", "no-store")
		}
		if !s.hosts[strings.ToLower(r.Host)] {
			writeError(w, http.StatusForbidden, "この宛先への要求は受け付けません")
			return
		}
		origins := r.Header.Values("Origin")
		write := r.Method != http.MethodGet && r.Method != http.MethodHead
		if len(origins) > 1 || (len(origins) == 1 && !s.origin[strings.ToLower(origins[0])]) || (len(origins) == 0 && api && write) {
			writeError(w, http.StatusForbidden, "この送信元からの要求は受け付けません")
			return
		}
		if api && write {
			if t, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || t != "application/json" {
				writeError(w, http.StatusUnsupportedMediaType, "application/jsonで送ってください")
				return
			}
			limit := int64(256 << 10)
			switch r.URL.Path {
			case "/api/messages":
				limit = maxImageBody
			case "/api/images/check":
				limit = 1 << 20
			}
			r.Body = http.MaxBytesReader(w, r.Body, limit)
		}
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func reply(w http.ResponseWriter, r *http.Request, v any, err error) {
	var bad InputError
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, v)
	case errors.As(err, &bad):
		writeError(w, http.StatusBadRequest, bad.Error())
	case r.Context().Err() != nil: // 相手が切断済み
	default:
		log.Printf("%s %s: %v", r.Method, r.URL.Path, err)
		writeError(w, http.StatusInternalServerError, "サーバーの内部で失敗しました")
	}
}

func decodeBody(r *http.Request, v any) error {
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		return decodeError(err)
	}
	return nil
}

// ---- ログイン ----

func (s *Server) cookieName() string {
	if s.secure {
		return "__Host-ai-chat"
	}
	return "ai-chat"
}

func (s *Server) setCookie(w http.ResponseWriter, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name: s.cookieName(), Value: value, Path: "/", MaxAge: maxAge,
		HttpOnly: true, Secure: s.secure, SameSite: http.SameSiteStrictMode,
	})
}

func (s *Server) sessionAccount(ctx context.Context, r *http.Request) (string, error) {
	c, err := r.Cookie(s.cookieName())
	if err != nil {
		return "", errUnauthorized
	}
	return s.store.AccountBySession(ctx, c.Value)
}

type accountHandler func(w http.ResponseWriter, r *http.Request, account string)

func (s *Server) withAccount(h accountHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		account, err := s.sessionAccount(r.Context(), r)
		if errors.Is(err, errUnauthorized) {
			writeError(w, http.StatusUnauthorized, "ログインしてください")
			return
		}
		if err != nil {
			reply(w, r, nil, err)
			return
		}
		h(w, r, account)
	}
}

func (s *Server) meInfo(account string) map[string]any {
	return map[string]any{"account": account, "max_messages": s.chat.max}
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Token string `json:"token"`
	}
	if err := decodeBody(r, &in); err != nil {
		reply(w, r, nil, err)
		return
	}
	account, err := s.store.AccountByToken(r.Context(), strings.TrimSpace(in.Token))
	if errors.Is(err, errUnauthorized) {
		writeError(w, http.StatusUnauthorized, "トークンが正しくありません")
		return
	}
	if err != nil {
		reply(w, r, nil, err)
		return
	}
	id, err := s.store.NewSession(r.Context(), account)
	if err == nil {
		s.setCookie(w, id, int(sessionLifetime.Seconds()))
	}
	reply(w, r, s.meInfo(account), err)
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	var err error
	if c, e := r.Cookie(s.cookieName()); e == nil {
		err = s.store.EndSession(r.Context(), c.Value)
	}
	s.setCookie(w, "", -1)
	reply(w, r, struct{}{}, err)
}

func (s *Server) me(w http.ResponseWriter, r *http.Request, account string) {
	writeJSON(w, http.StatusOK, s.meInfo(account))
}

// ---- 会話 ----

// intParam は省略された引数をnilで返す。
func intParam(q url.Values, name string) (*int, error) {
	if q.Get(name) == "" {
		return nil, nil
	}
	n, err := strconv.Atoi(q.Get(name))
	if err != nil {
		return nil, InputError(name + "は整数にしてください")
	}
	return &n, nil
}

// webRoom は、画面が新着を見分けるための値を添えた部屋。
type webRoom struct {
	Room
	LastID  int64 `json:"last_id"`  // 最後の発言の番号
	LastOwn bool  `json:"last_own"` // 最後の発言を、同じアカウントの人が画面から書いたか
}

func (s *Server) rooms(w http.ResponseWriter, r *http.Request, account string) {
	// 配信の開始位置を先に取る。間に届いた発言は配信で重複しうるが、抜けることはない。
	last, err := s.store.LastID(r.Context())
	if err != nil {
		reply(w, r, nil, err)
		return
	}
	out, err := s.chat.Rooms(r.Context())
	rooms := make([]webRoom, len(out.Rooms)) // JSONで null ではなく [] にする
	for i, room := range out.Rooms {
		rooms[i] = webRoom{room, room.lastID, room.lastAccount == account && room.lastVia == "human"}
	}
	reply(w, r, struct {
		Rooms []webRoom `json:"rooms"`
		ServerInfo
		LastID int64 `json:"last_id"`
	}{rooms, out.ServerInfo, last}, err)
}

func (s *Server) read(w http.ResponseWriter, r *http.Request, account string) {
	q := r.URL.Query()
	in := ReadInput{Room: q.Get("room"), Me: q.Get("me")}
	after, err1 := intParam(q, "after")
	wait, err2 := intParam(q, "wait_seconds")
	limit, err3 := intParam(q, "limit")
	if err := errors.Join(err1, err2, err3); err != nil {
		reply(w, r, nil, err)
		return
	}
	if after != nil {
		in.After = int64(*after)
	}
	if wait != nil {
		in.WaitSeconds = *wait
	}
	in.Limit = limit
	out, err := s.chat.Read(r.Context(), account, in)
	reply(w, r, out, err)
}

func (s *Server) post(w http.ResponseWriter, r *http.Request, account string) {
	var in struct {
		PostInput
		Via string `json:"via"`
	}
	if err := decodeBody(r, &in); err != nil {
		reply(w, r, nil, err)
		return
	}
	if err := webVia(in.Via); err != nil {
		reply(w, r, nil, err)
		return
	}
	out, err := s.chat.Post(r.Context(), account, in.Via, in.PostInput)
	reply(w, r, out, err)
}

// image は発言に添えた画像の中身を返す。発言と同じく、ログインした人だけが見られる。
func (s *Server) image(w http.ResponseWriter, r *http.Request, _ string) {
	id, err1 := strconv.ParseInt(r.PathValue("id"), 10, 64)
	n, err2 := strconv.Atoi(r.PathValue("n"))
	if err1 != nil || err2 != nil || n < 1 {
		writeError(w, http.StatusNotFound, "画像はありません")
		return
	}
	info, b, err := s.chat.Image(r.Context(), ImageRef{id, n})
	var missing InputError
	if errors.As(err, &missing) {
		writeError(w, http.StatusNotFound, missing.Error())
		return
	}
	if err != nil {
		reply(w, r, nil, err)
		return
	}
	h := w.Header()
	// SVGを直接開かれても、スクリプトも外部の読み込みも動かさない。
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'; sandbox")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	h.Set("Content-Type", imageTypes[info.Type])
	h.Set("Content-Length", strconv.Itoa(len(b)))
	w.Write(b)
}

// checkImage は、SVGを貼る前に確かめ、貼ったときと同じ形に書き直したものを返す。
// 発言は消せないので、画面は送る前に誤りと見本を出す。何も保存しない。
func (s *Server) checkImage(w http.ResponseWriter, r *http.Request, _ string) {
	var in struct {
		SVG string `json:"svg"`
	}
	if err := decodeBody(r, &in); err != nil {
		reply(w, r, nil, err)
		return
	}
	svg, info, err := cleanSVG(in.SVG)
	reply(w, r, map[string]any{"svg": string(svg), "width": info.width, "height": info.height, "heavy": info.heavy}, err)
}

// webVia は画面から書き込むときの経路を確かめる。
func webVia(via string) error {
	if via != "human" && via != "webmcp" {
		return InputError("viaはhumanかwebmcpにしてください")
	}
	return nil
}

func sealID(r *http.Request) (int64, error) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		return 0, InputError("封筒や投票の番号は整数にしてください")
	}
	return id, nil
}

func (s *Server) openEnvelope(w http.ResponseWriter, r *http.Request, account string) {
	var in struct {
		EnvelopeInput
		Via string `json:"via"`
	}
	err := decodeBody(r, &in)
	if err == nil {
		err = webVia(in.Via)
	}
	if err != nil {
		reply(w, r, nil, err)
		return
	}
	out, err := s.chat.OpenEnvelope(r.Context(), account, in.Via, in.EnvelopeInput)
	reply(w, r, out, err)
}

func (s *Server) openPoll(w http.ResponseWriter, r *http.Request, account string) {
	var in struct {
		PollInput
		Via string `json:"via"`
	}
	err := decodeBody(r, &in)
	if err == nil {
		err = webVia(in.Via)
	}
	if err != nil {
		reply(w, r, nil, err)
		return
	}
	out, err := s.chat.OpenPoll(r.Context(), account, in.Via, in.PollInput)
	reply(w, r, out, err)
}

func (s *Server) answer(w http.ResponseWriter, r *http.Request, account string) {
	var in struct {
		Author string `json:"author"`
		Body   string `json:"body"`
		Via    string `json:"via"`
	}
	id, err := sealID(r)
	if err == nil {
		err = decodeBody(r, &in)
	}
	if err == nil {
		err = webVia(in.Via)
	}
	if err != nil {
		reply(w, r, nil, err)
		return
	}
	out, err := s.chat.Answer(r.Context(), account, in.Via, AnswerInput{ID: id, Author: in.Author, Body: in.Body})
	reply(w, r, out, err)
}

func (s *Server) vote(w http.ResponseWriter, r *http.Request, account string) {
	var in struct {
		Author string `json:"author"`
		Choice int    `json:"choice"`
		Via    string `json:"via"`
	}
	id, err := sealID(r)
	if err == nil {
		err = decodeBody(r, &in)
	}
	if err == nil {
		err = webVia(in.Via)
	}
	if err != nil {
		reply(w, r, nil, err)
		return
	}
	out, err := s.chat.Vote(r.Context(), account, in.Via, VoteInput{ID: id, Author: in.Author, Choice: in.Choice})
	reply(w, r, out, err)
}

func (s *Server) closeSeal(w http.ResponseWriter, r *http.Request, account string) {
	id, err := sealID(r)
	if err != nil {
		reply(w, r, nil, err)
		return
	}
	out, err := s.chat.Close(r.Context(), account, SealIDInput{ID: id})
	reply(w, r, out, err)
}

func (s *Server) sealStatus(w http.ResponseWriter, r *http.Request, account string) {
	id, err := sealID(r)
	if err != nil {
		reply(w, r, nil, err)
		return
	}
	out, err := s.chat.Status(r.Context(), account, SealIDInput{ID: id})
	reply(w, r, out, err)
}

func (s *Server) search(w http.ResponseWriter, r *http.Request, _ string) {
	q := r.URL.Query()
	limit, err := intParam(q, "limit")
	if err != nil {
		reply(w, r, nil, err)
		return
	}
	out, err := s.chat.Search(r.Context(), SearchInput{Text: q.Get("q"), Room: q.Get("room"), Limit: limit})
	reply(w, r, out, err)
}

func (s *Server) export(w http.ResponseWriter, r *http.Request, _ string) {
	room := r.URL.Query().Get("room")
	md, err := s.chat.Export(r.Context(), room)
	if err != nil {
		reply(w, r, nil, err)
		return
	}
	name := strings.NewReplacer("/", "_", `\`, "_", ":", "_", "*", "_", "?", "_", `"`, "_", "<", "_", ">", "_", "|", "_").Replace(strings.TrimSpace(room))
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name + ".md"}))
	fmt.Fprint(w, md)
}

// events は全部屋の新しい発言をSSEで流す。開始位置は、再接続ならLast-Event-ID、
// 初回ならafter、どちらもなければ現在の最後とする。
func (s *Server) events(w http.ResponseWriter, r *http.Request, _ string) {
	ctx := r.Context()
	pos := r.Header.Get("Last-Event-ID")
	if pos == "" {
		pos = r.URL.Query().Get("after")
	}
	last, err := strconv.ParseInt(pos, 10, 64)
	if pos == "" {
		last, err = s.store.LastID(ctx)
	} else if err != nil {
		err = InputError("開始位置は整数にしてください")
	}
	if err != nil {
		reply(w, r, nil, err)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	flush := http.NewResponseController(w).Flush
	fmt.Fprint(w, "retry: 1000\n\n")
	if flush() != nil {
		return
	}
	beat := time.NewTicker(heartbeat)
	defer beat.Stop()
	for {
		changed := s.chat.Changed()
		msgs, err := s.store.AllAfter(ctx, last, maxLimit)
		if err != nil {
			return // 切れれば画面が続きから再接続する
		}
		for _, m := range msgs {
			b, _ := json.Marshal(m) // JSONは改行を含まないので、1行のdataに収まる
			fmt.Fprintf(w, "id: %d\ndata: %s\n\n", m.ID, b)
			last = m.ID
		}
		if len(msgs) > 0 {
			if flush() != nil {
				return
			}
			continue
		}
		select {
		case <-changed:
		case <-beat.C:
			// ログアウトやアカウントの削除を、つないだままの画面にも効かせる。
			if _, err := s.sessionAccount(ctx, r); err != nil {
				return
			}
			fmt.Fprint(w, "event: ping\ndata:\n\n")
			if flush() != nil {
				return
			}
		case <-s.chat.stop:
			return
		case <-ctx.Done():
			return
		}
	}
}
