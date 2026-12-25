package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"net/http"
	"slices"
	"strings"
	"time"
)

// assetToken は、index.htmlの中で表示用ファイルの版に置き換える文字列。
const assetToken = "ASSET_VERSION"

// staticFiles は画面のファイルを返す。
//
// 更新の後に古いCSSやJSが使われると、新しいHTMLと食い違って画面が崩れる。
// iOSのブラウザでは再読み込みでも古いものが残ることがあったので、
// index.htmlから読むファイルのURLに中身から求めた版を付け、中身が変わればURLも変える。
// 各ファイルにはETagも付け、確かめ直しで変わっていないことを伝えられるようにする。
type staticFiles struct {
	files   http.Handler
	etags   map[string]string // パス("/app.js"など) → ETag
	index   []byte            // 版を埋めたindex.html
	version string            // 表示用ファイル全体の版
}

func newStaticFiles(root fs.FS) (*staticFiles, error) {
	s := &staticFiles{files: http.FileServerFS(root), etags: map[string]string{}}
	var names []string
	all := sha256.New()
	err := fs.WalkDir(root, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		names = append(names, name)
		return nil
	})
	if err != nil {
		return nil, err
	}
	slices.Sort(names)
	for _, name := range names {
		b, err := fs.ReadFile(root, name)
		if err != nil {
			return nil, err
		}
		sum := sha256.Sum256(b)
		s.etags["/"+name] = `"` + hex.EncodeToString(sum[:8]) + `"`
		all.Write([]byte(name + "\x00"))
		all.Write(sum[:])
	}
	s.version = hex.EncodeToString(all.Sum(nil))[:12]
	index, err := fs.ReadFile(root, "index.html")
	if err != nil {
		return nil, err
	}
	s.index = bytes.ReplaceAll(index, []byte(assetToken), []byte(s.version))
	sum := sha256.Sum256(s.index)
	s.etags["/index.html"] = `"` + hex.EncodeToString(sum[:8]) + `"`
	return s, nil
}

func (s *staticFiles) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	if path == "/" || path == "/index.html" {
		w.Header().Set("ETag", s.etags["/index.html"])
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		http.ServeContent(w, r, "index.html", time.Time{}, bytes.NewReader(s.index))
		return
	}
	if etag, ok := s.etags[path]; ok && !strings.HasSuffix(path, "/") {
		w.Header().Set("ETag", etag)
	}
	s.files.ServeHTTP(w, r)
}
