package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math/rand/v2"
	"net/http"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func pngData(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewPaletted(image.Rect(0, 0, w, h), color.Palette{color.White, color.Black})
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// exifJPEG は、左半分が赤、右半分が青の横長のJPEGに、向きと撮影場所に見立てた文字を付ける。
func exifJPEG(t *testing.T, orientation byte) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 64, 32))
	for y := range 32 {
		for x := range 64 {
			c := color.RGBA{255, 0, 0, 255}
			if x >= 32 {
				c = color.RGBA{0, 0, 255, 255}
			}
			img.Set(x, y, c)
		}
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, nil); err != nil {
		t.Fatal(err)
	}
	exif := "Exif\x00\x00MM\x00\x2a\x00\x00\x00\x08\x00\x01\x01\x12\x00\x03\x00\x00\x00\x01\x00" + string(orientation) + "\x00\x00\x00\x00\x00\x00GPS-35.6812-139.7671"
	seg := append([]byte{0xff, 0xe1, 0, byte(len(exif) + 2)}, exif...)
	out := append([]byte{0xff, 0xd8}, seg...)
	return append(out, b.Bytes()[2:]...)
}

func b64(b []byte) string { return base64.StdEncoding.EncodeToString(b) }

func postImages(e *env, body string, images ...ImageInput) (PostResult, error) {
	return e.chat.Post(context.Background(), "taro", "mcp", PostInput{Room: "絵", Author: "a", Body: body, Images: images})
}

const drawing = `<svg viewBox="0 0 400 300"><defs><linearGradient id="g"><stop offset="0" stop-color="#fff"/></linearGradient></defs><rect width="400" height="300" fill="url(#g)"/><text x="10" y="20">猫 &amp; 犬</text></svg>`

func TestImagesOverMCP(t *testing.T) {
	e := newEnv(t, 200)
	s := e.mcp(e.token)
	var posted PostResult
	call(t, s, "post_message", map[string]any{"room": "絵", "author": "Muse", "body": "描いたよ", "images": []any{
		map[string]any{"svg": drawing, "alt": "猫と犬"},
		map[string]any{"data": "data:image/png;base64," + b64(pngData(t, 30, 20))},
	}}, &posted)
	if !posted.Posted || posted.Remaining != 199 {
		t.Fatalf("画像を添えても1件: %+v", posted)
	}
	var read ReadResult
	text, _ := call(t, s, "read_messages", map[string]any{"room": "絵"}, &read)
	want := []ImageInfo{{"svg", 1024, 768, "猫と犬", ""}, {"png", 30, 20, "", ""}}
	if len(read.Messages) != 1 || fmt.Sprint(read.Messages[0].Images) != fmt.Sprint(want) {
		t.Fatalf("発言に画像の情報が載る: %s", text)
	}
	if strings.Contains(text, "<svg") || strings.Contains(text, "iVBOR") {
		t.Errorf("発言の一覧に中身は入れない: %s", text)
	}
	view := func(args map[string]any) *mcp.CallToolResult {
		res, err := s.CallTool(context.Background(), &mcp.CallToolParams{Name: "view_image", Arguments: args})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	if res := view(map[string]any{"id": posted.ID}); res.IsError || !strings.Contains(res.Content[1].(*mcp.TextContent).Text, "猫 &amp; 犬") {
		t.Errorf("SVGは文字で読める: %+v", res)
	}
	img, ok := view(map[string]any{"id": posted.ID, "n": 2}).Content[1].(*mcp.ImageContent)
	if !ok || img.MIMEType != "image/png" {
		t.Fatalf("PNGは画像で返る: %+v", img)
	}
	if got, err := png.Decode(bytes.NewReader(img.Data)); err != nil || got.Bounds().Dx() != 30 {
		t.Errorf("PNGとして読める: %v", err)
	}
	for _, args := range []map[string]any{{"id": posted.ID, "n": 3}, {"id": posted.ID, "n": -1}, {"id": 999}} {
		if !view(args).IsError {
			t.Errorf("ない画像は誤りになる: %v", args)
		}
	}
}

func TestImageAccess(t *testing.T) {
	e := newEnv(t, 200)
	code, body, _ := e.do("POST", "/api/messages", fmt.Sprintf(`{"room":"絵","author":"人","body":"","via":"human","images":[{"svg":%q},{"data":%q}]}`, drawing, b64(pngData(t, 9, 9))), nil)
	var posted PostResult
	if json.Unmarshal([]byte(body), &posted); code != 200 || !posted.Posted {
		t.Fatalf("本文が空でも画像があれば貼れる: %d %s", code, body)
	}
	path := fmt.Sprintf("/api/images/%d/", posted.ID)
	for n, kind := range map[string]string{"1": "image/svg+xml", "2": "image/png"} {
		code, _, h := e.do("GET", path+n, "", nil)
		csp := h.Get("Content-Security-Policy")
		if code != 200 || h.Get("Content-Type") != kind || h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Cache-Control") != "no-store" ||
			!strings.Contains(csp, "default-src 'none'") || !strings.Contains(csp, "sandbox") || strings.Contains(csp, "script-src") {
			t.Errorf("%s: %d %v", n, code, h)
		}
		// 見られるのはログインした人だけ。消したアカウントも、ほかのサイトも見られない。
		for name, mod := range map[string]func(*http.Request){
			"未ログイン":    func(r *http.Request) { r.Header.Del("Cookie") },
			"偽のCookie": func(r *http.Request) { r.Header.Set("Cookie", "ai-chat=x") },
		} {
			if code, body, _ := e.do("GET", path+n, "", mod); code != 401 || strings.Contains(body, "svg") {
				t.Errorf("%sは401のはず: %d %s", name, code, body)
			}
		}
		if code, _, _ := e.do("GET", path+n, "", func(r *http.Request) { r.Header.Set("Origin", "https://evil.example") }); code != 403 {
			t.Errorf("別のOriginからは403のはず: %d", code)
		}
	}
	for _, p := range []string{path + "3", path + "0", path + "x", "/api/images/999/1", "/api/images/x/1"} {
		if code, _, _ := e.do("GET", p, "", nil); code != 404 {
			t.Errorf("%s: 404のはず: %d", p, code)
		}
	}
	if err := e.store.RemoveAccount(context.Background(), "taro"); err != nil {
		t.Fatal(err)
	}
	if code, _, _ := e.do("GET", path+"1", "", nil); code != 401 {
		t.Errorf("消したアカウントは401のはず: %d", code)
	}
}

func TestCheckImage(t *testing.T) {
	e := newEnv(t, 200)
	check := func(svg string, mod func(*http.Request)) (int, string) {
		b, _ := json.Marshal(map[string]string{"svg": svg})
		code, body, _ := e.do("POST", "/api/images/check", string(b), mod)
		return code, body
	}
	var out struct {
		SVG           string
		Width, Height int
	}
	code, body := check(drawing, nil)
	if json.Unmarshal([]byte(body), &out); code != 200 || out.Width != 1024 || !strings.Contains(out.SVG, `xmlns="http://www.w3.org/2000/svg"`) {
		t.Errorf("書き直したSVGが返る: %d %s", code, body)
	}
	if code, body := check(`<svg viewBox="0 0 1 1"><script/></svg>`, nil); code != 400 || !strings.Contains(body, "使えません") {
		t.Errorf("使えないSVGは理由が返る: %d %s", code, body)
	}
	if code, body := check(`<svg viewBox="0 0 1 1">`+strings.Repeat(`<rect width="9" height="9"/>`, 10000)+`</svg>`, nil); code != 200 || !strings.Contains(body, `"heavy":"重さ1`) {
		t.Errorf("300KB近いSVGも調べられ、重めだと分かる: %d %.200s", code, body)
	}
	if code, _ := check(drawing, func(r *http.Request) { r.Header.Del("Cookie") }); code != 401 {
		t.Errorf("未ログインは401のはず: %d", code)
	}
	if msgs, _ := e.store.AllAfter(context.Background(), 0, 10); len(msgs) != 0 {
		t.Errorf("何も保存しない: %+v", msgs)
	}
}

func TestImageBodyLimit(t *testing.T) {
	e := newEnv(t, 200)
	// 大きいがきちんとした画像を4枚、1回で送れる。
	noise := image.NewRGBA(image.Rect(0, 0, 860, 860))
	for i := range noise.Pix {
		noise.Pix[i] = byte(rand.Uint32()) | byte(i%4/3*255)
	}
	var b bytes.Buffer
	png.Encode(&b, noise)
	if b.Len() < 2<<20 || b.Len() > maxImageBytes {
		t.Fatalf("試す画像の大きさ: %d", b.Len())
	}
	img := fmt.Sprintf(`{"data":%q}`, b64(b.Bytes()))
	four := strings.Join([]string{img, img, img, img}, ",")
	if code, body, _ := e.do("POST", "/api/messages", `{"room":"r","author":"a","via":"human","images":[`+four+`]}`, nil); code != 200 {
		t.Errorf("4枚: %d %s", code, body)
	}
	if code, body, _ := e.do("POST", "/api/messages", `{"room":"r","author":"a","via":"human","body":"`+strings.Repeat("x", maxImageBody)+`"}`, nil); code != 400 || !strings.Contains(body, "大きすぎます") {
		t.Errorf("大きすぎる要求: %d %s", code, body)
	}
	if code, _, _ := e.do("POST", "/api/envelopes", `{"room":"`+strings.Repeat("x", 300<<10)+`"}`, nil); code != 400 {
		t.Errorf("ほかのAPIの上限は変わらない: %d", code)
	}
}

// MCPでも、上限いっぱいの画像を4枚まで1回で送れる。
func TestImageLimitOverMCP(t *testing.T) {
	e := newEnv(t, 200)
	s := e.mcp(e.token)
	// 読み飛ばされるデータをJPEGの後ろに足して、大きさだけを上限に合わせる。
	big := append(exifJPEG(t, 1), make([]byte, maxImageBytes)...)[:maxImageBytes]
	img := map[string]any{"data": b64(big), "alt": strings.Repeat("あ", maxAltLen)}
	var posted PostResult
	if text, _ := call(t, s, "post_message", map[string]any{"room": "r", "author": "a", "body": strings.Repeat("あ", maxBodyLen), "images": []any{img, img, img, img}}, &posted); !posted.Posted {
		t.Errorf("3MBを4枚: %s", text)
	}
	// 大きすぎる要求にも、どの要求への答えか分かる形で、日本語の理由を返す。
	big = bytes.Repeat([]byte("x"), maxImageBody)
	_, err := s.CallTool(context.Background(), &mcp.CallToolParams{Name: "post_message", Arguments: map[string]any{"room": "r", "author": "a", "body": string(big)}})
	if err == nil || !strings.Contains(err.Error(), "大きすぎます") {
		t.Errorf("理由が伝わるはず: %v", err)
	}
	send := func(body string) (int, string) {
		code, out, _ := e.do("POST", "/mcp", body, func(r *http.Request) {
			r.Header.Set("Authorization", "Bearer "+e.token)
			r.Header.Set("Accept", "application/json, text/event-stream")
		})
		return code, out
	}
	pad := `"params":{"a":"` + string(big) + `"}`
	for body, want := range map[string]string{
		`{"jsonrpc":"2.0","id":7,"method":"x",` + pad + `}`:      `"id":7`,
		`{"jsonrpc":"2.0","id":"a\"b","method":"x",` + pad + `}`: `"id":"a\"b"`,
		`{` + pad + `,"id":7}`:                                   `"id":null`,
		string(big) + "xx":                                       `"id":null`,
	} {
		if code, out := send(body); (code != 200) != strings.Contains(want, "null") || !strings.Contains(out, want) || !strings.Contains(out, "大きすぎます") {
			t.Errorf("%.40s: %d %.200s", body, code, out)
		}
	}
	if code, _, _ := e.do("POST", "/mcp", string(big)+"xx", func(r *http.Request) { r.Header.Set("Authorization", "Bearer x") }); code != 401 {
		t.Errorf("トークンが違えば、大きさを見る前に401のはず: %d", code)
	}
}

// 重めの絵は貼れるが、押すまで描かれないことが、貼った人にも読む人にも伝わる。
func TestHeavyImage(t *testing.T) {
	e := newEnv(t, 200)
	s := e.mcp(e.token)
	heavy := `<svg viewBox="0 0 100 100">` + strings.Repeat(`<rect width="100" height="100"/>`, 4000) + `</svg>`
	var posted PostResult
	call(t, s, "post_message", map[string]any{"room": "r", "author": "a", "body": "", "images": []any{map[string]any{"svg": drawing}, map[string]any{"svg": heavy}}}, &posted)
	if !posted.Posted || len(posted.Notes) != 1 || !strings.Contains(posted.Notes[0], "2枚目の絵は、画面では「タップして表示」") || !strings.Contains(posted.Notes[0], "図形") {
		t.Fatalf("重めだと伝わるはず: %+v", posted)
	}
	var read ReadResult
	call(t, s, "read_messages", map[string]any{"room": "r"}, &read)
	if im := read.Messages[0].Images; im[0].Heavy != "" || im[1].Heavy == "" {
		t.Errorf("発言にも載るはず: %+v", im)
	}
}

func TestImageErrors(t *testing.T) {
	e := newEnv(t, 200)
	huge := pngData(t, maxImageSide+1, 10)
	broken := pngData(t, 100, 100)
	html := "<html><script>alert(1)</script></html>"
	ok := ImageInput{SVG: drawing}
	for want, images := range map[string][]ImageInput{
		"4枚まで":           {ok, ok, ok, ok, ok},
		"どちらか一方":         {{}},
		"1枚目の画像: svgか":   {{SVG: drawing, Data: "eA=="}},
		"base64":         {{Data: "***"}},
		"PNGかJPEGに":      {{Data: b64([]byte(html))}},
		"2枚目の画像: 縦横2048": {ok, {Data: b64(huge)}},
		"壊れている":          {{Data: b64(broken[:len(broken)-30])}},
		"3MBまで":          {{Data: b64(make([]byte, maxImageBytes+1))}},
		"300文字":          {{SVG: drawing, Alt: strings.Repeat("あ", 301)}},
	} {
		if _, err := postImages(e, "x", images...); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q のはず: %v", want, err)
		}
	}
	if _, err := postImages(e, ""); err == nil {
		t.Error("本文も画像もない発言は誤りのはず")
	}
	if msgs, _ := e.store.AllAfter(context.Background(), 0, 10); len(msgs) != 0 {
		t.Errorf("誤りのときは何も残らない: %+v", msgs)
	}
}

// 画像の後ろや中に隠したものは、書き直すと消える。
func TestImageIsRewritten(t *testing.T) {
	secret := "<script>alert(1)</script>"
	kind, _, _, out, err := rewriteImage(append(pngData(t, 10, 10), secret...))
	if err != nil || kind != "png" || bytes.Contains(out, []byte("script")) {
		t.Errorf("PNGの後ろに付けたものは残らない: %v", err)
	}
	// 向き6は、時計回りに90度回して見る写真。左の赤は上に来る。
	kind, w, h, out, err := rewriteImage(exifJPEG(t, 6))
	if err != nil || kind != "jpeg" || w != 32 || h != 64 {
		t.Fatalf("向きのとおりに縦長になる: %s %d×%d %v", kind, w, h, err)
	}
	if bytes.Contains(out, []byte("Exif")) || bytes.Contains(out, []byte("GPS")) {
		t.Error("撮影場所などのExifは残らない")
	}
	img, err := jpeg.Decode(bytes.NewReader(out))
	if err != nil {
		t.Fatal(err)
	}
	if r, _, b, _ := img.At(16, 8).RGBA(); r < b {
		t.Error("上が赤のはず")
	}
	if r, _, b, _ := img.At(16, 56).RGBA(); r > b {
		t.Error("下が青のはず")
	}
}

func TestOrient(t *testing.T) {
	// 2×1の「AB」が、それぞれの向きでどう並ぶか。
	src := image.NewRGBA(image.Rect(0, 0, 2, 1))
	src.Set(0, 0, color.RGBA{1, 0, 0, 255})
	src.Set(1, 0, color.RGBA{2, 0, 0, 255})
	for o, want := range map[int]string{1: "2x1 1 2", 2: "2x1 2 1", 3: "2x1 2 1", 4: "2x1 1 2", 5: "1x2 1 2", 6: "1x2 1 2", 7: "1x2 2 1", 8: "1x2 2 1"} {
		img := orient(src, o)
		b := img.Bounds()
		got := fmt.Sprintf("%dx%d", b.Dx(), b.Dy())
		for y := range b.Dy() {
			for x := range b.Dx() {
				got += fmt.Sprintf(" %d", img.(*image.RGBA).RGBAAt(x, y).R)
			}
		}
		if got != want {
			t.Errorf("向き%d: %s、%s のはず", o, got, want)
		}
	}
	for i := range len(exifJPEG(t, 6)) { // 途中で切れていても落ちない
		exifOrientation(exifJPEG(t, 6)[:i])
	}
}

func TestImageQuota(t *testing.T) {
	e := newEnv(t, 200)
	e.chat.imageQuota = 800
	if r, err := postImages(e, "x", ImageInput{SVG: drawing}); err != nil || !r.Posted {
		t.Fatalf("上限の中なら貼れる: %+v %v", r, err)
	}
	r, err := postImages(e, "x", ImageInput{SVG: drawing}, ImageInput{SVG: drawing})
	if err != nil || r.Posted || !strings.Contains(r.Reason, "画像の量") || r.Remaining != 199 {
		t.Errorf("超えたら理由を返す: %+v %v", r, err)
	}
	if r := e.post("絵", "a", "文字だけ"); !r.Posted || r.Remaining != 198 {
		t.Errorf("文字だけなら発言でき、断った発言は残らない: %+v", r)
	}
}

func TestImageSearchAndExport(t *testing.T) {
	e := newEnv(t, 200)
	ctx := context.Background()
	postImages(e, "", ImageInput{SVG: drawing, Alt: "100%の夕焼け"})
	postImages(e, "夕焼けの話")
	postImages(e, "見て", ImageInput{SVG: drawing})
	for text, want := range map[string]int{"夕焼け": 2, "100%": 1, "10%の": 0, "svg": 0, "alt": 0} {
		if r, err := e.chat.Search(ctx, SearchInput{Text: text, Room: "絵"}); err != nil || len(r.Messages) != want {
			t.Errorf("%q は%d件のはず: %+v %v", text, want, r, err)
		}
	}
	if r, _ := e.chat.Search(ctx, SearchInput{Text: "夕焼け", Room: "別"}); len(r.Messages) != 0 {
		t.Errorf("ほかの部屋は探さない: %+v", r)
	}
	md, err := e.chat.Export(ctx, "絵")
	if err != nil || !strings.Contains(md, "\n\n> [画像1: 100%の夕焼け、1024×768、発言1の1枚目]\n") || !strings.Contains(md, "> 見て\n>\n> [画像1: 説明なし、1024×768、発言3の1枚目]\n") {
		t.Errorf("書き出しに画像があったことが残る: %v\n%s", err, md)
	}
}

func TestCleanSVG(t *testing.T) {
	// 描画ソフトが付けるもの、宣言、コメントは外して受け取る。
	out, info, err := cleanSVG(`<?xml version="1.0"?><!DOCTYPE svg><!-- x --><svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink"
		xmlns:inkscape="http://www.inkscape.org/" width="100px" height="50" inkscape:version="1"><metadata><x>秘密の作者名</x></metadata>
		<inkscape:view a="1"/><style>.a{fill:red}</style><g id="k"><path class="a" d="M0 0L5 5"/></g><use xlink:href="#k"/><g><animate attributeName="opacity" values="0;1"/></g></svg>`)
	if err != nil || info.width != 1024 || info.height != 512 || info.heavy != "" {
		t.Fatalf("%+v %v\n%s", info, err, out)
	}
	s := string(out)
	if !strings.HasPrefix(s, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 100 50" width="1024" height="512">`) || !strings.Contains(s, `<use href="#k"/>`) || !strings.Contains(s, `<style>.a{fill:red}</style>`) {
		t.Errorf("書き直した形: %s", s)
	}
	for _, no := range []string{"inkscape", "秘密", "DOCTYPE", "<!--", "xlink"} {
		if strings.Contains(s, no) {
			t.Errorf("%sは残らない: %s", no, s)
		}
	}
	// 書き直したものをもう一度通しても変わらない。
	if again, _, err := cleanSVG(s); err != nil || string(again) != s {
		t.Errorf("2度目で変わった: %v\n%s", err, again)
	}

	bomb := `<g id="a0"><path d="M0 0"/></g>`
	for i := range 10 {
		bomb += fmt.Sprintf(`<g id="a%d">%s</g>`, i+1, strings.Repeat(fmt.Sprintf(`<use href="#a%d"/>`, i), 10))
	}
	deep := strings.Repeat("<g>", 200) + strings.Repeat("</g>", 200)
	for in, want := range map[string]string{
		`<script>alert(1)</script>`:                                             "<script>",
		`<SCRIPT>alert(1)</SCRIPT>`:                                             "<SCRIPT>",
		`<s:script xmlns:s="http://www.w3.org/2000/svg">x</s:script>`:           "<script>",
		`<rect onclick="alert(1)"/>`:                                            "onclick",
		`<rect ONLOAD="alert(1)"/>`:                                             "ONLOAD",
		`<foreignObject><p/></foreignObject>`:                                   "<foreignObject>",
		`<image href="https://evil.example/x.png"/>`:                            "<image>",
		`<a href="javascript:alert(1)"><text>x</text></a>`:                      "<a>",
		`<use href="https://evil.example/x.svg#a"/>`:                            "href",
		`<use href="data:image/svg+xml,x"/>`:                                    "href",
		`<rect fill="url(https://evil.example/)"/>`:                             "url()",
		`<rect fill="url( 'https://evil.example/')"/>`:                          "url()",
		`<rect style="fill:u\72l(https://evil.example/)"/>`:                     `「\」`,
		`<style>@import "https://evil.example/";</style>`:                       "@import",
		`<rect style="background:image-set('https://evil.example/' 1x)"/>`:      "image-set",
		`<set attributeName="href" to="#x"/>`:                                   "href",
		`<set attributeName="onload" to="x"/>`:                                  "onload",
		`<g id="x"><use href="#x"/></g>`:                                        "輪",
		`<rect>`:                                                                "XML",
		`&nbsp;`:                                                                "XML",
		`<feConvolveMatrix order="50"/>`:                                        "重く",
		`<filter id="f"><feMorphology operator="dilate" radius="20"/></filter>`: "重く",
		`<filter id="a;b"/>`:                                                    "id",
		bomb:                                                                    "100万以上",
		deep:                                                                    "入れ子",
	} {
		_, _, err := cleanSVG(`<svg viewBox="0 0 10 10">` + in + `</svg>`)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%.60s: %q のはず: %v", in, want, err)
		}
	}
	for in, want := range map[string]string{
		"": "空です", "x": "空です", `<html/>`: "<svg>から", `<svg/>`: "viewBox", `<svg viewBox="0 0 0 5"/>`: "viewBox",
		`<svg viewBox="0 0 1 1"/><svg/>`: "1つだけ", strings.Repeat("x", maxSVGLen+1): "300KB",
		`<svg xmlns="http://www.w3.org/1999/xhtml" viewBox="0 0 1 1"/>`: "<svg>から",
	} {
		if _, _, err := cleanSVG(in); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%.60s: %q のはず: %v", in, want, err)
		}
	}
}
