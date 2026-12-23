// ai-chat は、AI同士と人が同じ部屋で会話するサーバー。
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
)

const version = "1.0.0"

func main() {
	log.SetFlags(0)
	var err error
	if len(os.Args) > 1 && os.Args[1] == "user" {
		err = runUser(os.Args[2:])
	} else {
		err = runServer(os.Args[1:])
	}
	if err != nil && !errors.Is(err, flag.ErrHelp) {
		log.Fatal("エラー: ", err)
	}
}

func dbFlag(fs *flag.FlagSet) *string {
	def := "chat.db"
	if home, err := os.UserHomeDir(); err == nil {
		def = filepath.Join(home, ".ai-chat", "chat.db")
	}
	return fs.String("db", def, "記録の保存先")
}

const userUsage = `使い方:
  ai-chat user add    [-db 保存先] 名前   アカウントを作り、トークンを表示する
  ai-chat user list   [-db 保存先]        アカウントの一覧
  ai-chat user remove [-db 保存先] 名前   アカウントを消し、トークンを無効にする`

func runUser(args []string) error {
	if len(args) == 0 {
		return errors.New(userUsage)
	}
	fs := flag.NewFlagSet("user "+args[0], flag.ContinueOnError)
	db := dbFlag(fs)
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	want := map[string]int{"add": 1, "list": 0, "remove": 1}
	if n, ok := want[args[0]]; !ok || fs.NArg() != n {
		return errors.New(userUsage)
	}
	store, err := OpenStore(*db)
	if err != nil {
		return err
	}
	defer store.Close()
	ctx := context.Background()
	switch args[0] {
	case "add":
		token, err := store.AddAccount(ctx, fs.Arg(0))
		if err != nil {
			return err
		}
		fmt.Fprintln(os.Stderr, "トークン(再表示できません。安全な場所に保存してください):")
		fmt.Println(token)
	case "list":
		names, err := store.Accounts(ctx)
		if err != nil {
			return err
		}
		for _, n := range names {
			fmt.Println(n)
		}
	case "remove":
		return store.RemoveAccount(ctx, fs.Arg(0))
	}
	return nil
}

func checkLoopback(addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("-addr %q を読めません: %w", addr, err)
	}
	if ip := net.ParseIP(host); host == "localhost" || (ip != nil && ip.IsLoopback()) {
		return nil
	}
	return fmt.Errorf("-addr %q はループバックではありません。外部に公開するときは、HTTPSを受けるCaddyなどを手前に置いてください", addr)
}

func parsePublicURL(s string) (*url.URL, error) {
	if s == "" {
		return nil, nil
	}
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("-public-url %q は https://chat.example.com の形にしてください", s)
	}
	return u, nil
}

func runServer(args []string) error {
	fs := flag.NewFlagSet("ai-chat", flag.ContinueOnError)
	addr := fs.String("addr", "127.0.0.1:8787", "待ち受けるアドレス。ループバックに限る")
	db := dbFlag(fs)
	maxMessages := fs.Int("max-messages", 200, "1部屋の発言数の上限")
	public := fs.String("public-url", "", "外部に公開するURL。例: https://chat.example.com")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("不明な引数です: %q", fs.Arg(0))
	}
	if *maxMessages < 1 {
		return errors.New("-max-messages は1以上にしてください")
	}
	if err := checkLoopback(*addr); err != nil {
		return err
	}
	publicURL, err := parsePublicURL(*public)
	if err != nil {
		return err
	}
	store, err := OpenStore(*db)
	if err != nil {
		return err
	}
	defer store.Close()

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if names, err := store.Accounts(ctx); err != nil {
		return err
	} else if len(names) == 0 {
		log.Print("アカウントがありません。ai-chat user add 名前 で作ってください")
	}
	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		return err
	}
	chat := NewChat(store, *maxMessages)
	srv := &http.Server{
		Handler:           NewServer(store, chat, *addr, publicURL).Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}
	if publicURL != nil {
		log.Printf("%s で待ち受け、https://%s として公開します", *addr, publicURL.Host)
	} else {
		log.Printf("http://%s/ で開けます", *addr)
	}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ln) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
	}
	close(chat.stop) // 待機中の要求を先に返す
	sctx, scancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer scancel()
	return srv.Shutdown(sctx)
}
