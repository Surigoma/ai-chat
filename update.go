package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/creativeprojects/go-selfupdate"
)

// version はリリースのビルドで埋め込む。手元のビルドは dev のままで、更新しない。
var version = "dev"

const (
	updateRepo     = "Surigoma/ai-chat"
	updateInterval = time.Hour
)

// selfUpdate は、GitHubに今より新しいリリースがあれば実行ファイルを入れ替え、
// その版を返す。なければ空文字を返す。新しい版は次の起動から動く。
func selfUpdate(ctx context.Context) (string, error) {
	if version == "dev" {
		return "", errors.New("手元でビルドしたai-chatは更新できません。リリース版を使ってください")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	up, err := selfupdate.NewUpdater(selfupdate.Config{
		Validator: &selfupdate.ChecksumValidator{UniqueFilename: "checksums.txt"},
	})
	if err != nil {
		return "", err
	}
	rel, found, err := up.DetectLatest(ctx, selfupdate.ParseSlug(updateRepo))
	if err != nil {
		return "", fmt.Errorf("リリースを確認できません: %w", err)
	}
	if !found || !rel.GreaterThan(version) {
		return "", nil
	}
	exe, err := selfupdate.ExecutablePath()
	if err != nil {
		return "", err
	}
	if err := up.UpdateTo(ctx, rel, exe); err != nil {
		return "", fmt.Errorf("%s に更新できません: %w", rel.Version(), err)
	}
	return rel.Version(), nil
}

// autoUpdate は更新を定期的に確かめ、入れ替えたら restart を呼んで終わる。
func autoUpdate(ctx context.Context, restart func()) {
	tick := time.NewTicker(updateInterval)
	defer tick.Stop()
	for {
		v, err := selfUpdate(ctx)
		if err != nil && ctx.Err() == nil {
			log.Print("自動更新: ", err)
		}
		if v != "" {
			log.Printf("%s から %s に更新しました。再起動のため終了します", version, v)
			restart()
			return
		}
		select {
		case <-tick.C:
		case <-ctx.Done():
			return
		}
	}
}
