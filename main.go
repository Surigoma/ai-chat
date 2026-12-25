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
	"os"
	"os/signal"
	"syscall"
	"time"
)

const usage = `使い方:
  ai-chat [-config ファイル]                    サーバーを動かす
  ai-chat [-config ファイル] user add 名前      アカウントを作り、トークンを表示する
  ai-chat [-config ファイル] user list          アカウントの一覧
  ai-chat [-config ファイル] user remove 名前   アカウントを消し、トークンを無効にする
  ai-chat [-config ファイル] caddyfile          Caddyの設定を表示する
  ai-chat update                                最新のリリースに入れ替える
  ai-chat version                               版を表示する

-config を省くと、/etc/ai-chat、今のフォルダの順に
config.toml、config.yaml、config.yml、config.json を探す。
`

func main() {
	log.SetFlags(0)
	flag.Usage = func() { fmt.Fprint(os.Stderr, usage) }
	path := flag.String("config", "", "設定ファイル")
	flag.Parse()
	if err := run(*path, flag.Args()); err != nil {
		log.Fatal("エラー: ", err)
	}
}

func run(path string, args []string) error {
	if len(args) == 1 {
		switch args[0] {
		case "version":
			fmt.Println(version)
			return nil
		case "update":
			v, err := selfUpdate(context.Background())
			if err != nil {
				return err
			}
			if v == "" {
				fmt.Println("最新です:", version)
			} else {
				fmt.Printf("%s から %s に更新しました。動いているサーバーは再起動してください\n", version, v)
			}
			return nil
		}
	}
	cfg, err := LoadConfig(path)
	if err != nil {
		return err
	}
	switch {
	case len(args) == 0:
		return runServer(cfg)
	case args[0] == "user":
		return runUser(cfg, args[1:])
	case args[0] == "caddyfile" && len(args) == 1:
		s, err := cfg.Caddyfile()
		fmt.Print(s)
		return err
	}
	return errors.New("コマンドが違います\n" + usage)
}

func runUser(cfg Config, args []string) error {
	want := map[string]int{"add": 2, "list": 1, "remove": 2}
	if len(args) == 0 || want[args[0]] != len(args) {
		return errors.New("コマンドが違います\n" + usage)
	}
	store, err := OpenStore(cfg.DB)
	if err != nil {
		return err
	}
	defer store.Close()
	ctx := context.Background()
	switch args[0] {
	case "add":
		token, err := store.AddAccount(ctx, args[1])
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
		return store.RemoveAccount(ctx, args[1])
	}
	return nil
}

func runServer(cfg Config) error {
	store, err := OpenStore(cfg.DB)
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
	ln, err := net.Listen("tcp", cfg.Addr)
	if err != nil {
		return err
	}
	chat := NewChat(store, cfg.MaxMessages)
	chat.imageQuota = int64(cfg.MaxImageMB) << 20
	srv := &http.Server{
		Handler:           NewServer(store, chat, cfg.Addr, cfg.Domain).Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}
	if cfg.Domain != "" {
		log.Printf("%s で待ち受け、https://%s として公開します", cfg.Addr, cfg.Domain)
	} else {
		log.Printf("http://%s/ で開けます", cfg.Addr)
	}
	log.Print("版: ", version)
	if cfg.AutoUpdate {
		go autoUpdate(ctx, cancel)
	}
	go chat.RunDeadlines(ctx)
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
