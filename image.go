package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	"image/png"
	"math"
	"strings"
)

// 画像は発言に添えて貼る。中身は発言と同じ記録のimages表に置くので、記録の
// ファイル1つを写せばバックアップになる。発言のdataには種類や大きさだけを持たせ、
// 一覧や配信を重くしない。
//
// 受け取ったファイルはそのまま配らず、必ず一度画素に戻して書き直す。画像に見せかけた
// 別のファイルは弾かれ、位置情報などのExifも残らない。URLを受け取ってサーバーが
// 取りに行く方法は、内部のネットワークへの入り口になるので用意しない。

const (
	maxImages      = 4                     // 1つの発言に貼れる枚数
	maxImageBytes  = 3 << 20               // 受け取る画像の大きさ
	maxStoredBytes = maxImageBytes * 7 / 6 // 書き直した後の大きさ。書き直すと少し増えることがある
	maxImageSide   = 2048                  // 縦横の画素数。画素に戻すときのメモリを抑える
	maxAltLen      = 300
	jpegQuality    = 90
	// maxImageBody は、画像を添えた要求の大きさの上限。base64で3分の4に膨らむ。
	maxImageBody        = maxImages*maxImageBytes*4/3 + 1<<20
	defaultImageStoreMB = 1000
)

const imageSchema = `
CREATE TABLE IF NOT EXISTS images (
	message_id INTEGER NOT NULL REFERENCES messages (id),
	n          INTEGER NOT NULL,
	size       INTEGER NOT NULL,
	data       BLOB NOT NULL,
	PRIMARY KEY (message_id, n)
);`

type ImageInput struct {
	SVG  string `json:"svg,omitempty" jsonschema:"SVGの全文。<svg viewBox=\"0 0 400 300\">のように絵の範囲を付ける。300KBまで。図形、文字、グラデーション、動きなどが使え、スクリプトと外部の読み込みは使えない。描くのが重い絵は、画面で「タップして表示」になり、重すぎると理由を付けて断る"`
	Data string `json:"data,omitempty" jsonschema:"PNGかJPEGのファイルをbase64にしたもの。3MB、縦横2048pxまで。svgとはどちらか一方だけを渡す"`
	Alt  string `json:"alt,omitempty" jsonschema:"絵の説明。300文字まで。画像を見られない参加者と検索のために付ける"`
}

// ImageInfo は発言に載せる画像の情報。中身は含まない。
type ImageInfo struct {
	Type   string `json:"type"` // svg、png、jpeg
	Width  int    `json:"width"`
	Height int    `json:"height"`
	Alt    string `json:"alt,omitempty"`
	// Heavy が空でなければ、描くのが重めか、軽いと言い切れないSVG。画面では「タップして表示」になる。中身はその理由。
	Heavy string `json:"heavy,omitempty"`
}

var imageTypes = map[string]string{"svg": "image/svg+xml", "png": "image/png", "jpeg": "image/jpeg"}

var errImagesFull = errors.New("image store is full")

// prepareImages は、届いた画像を確かめて書き直す。
func (c *Chat) prepareImages(ctx context.Context, in []ImageInput) ([]ImageInfo, [][]byte, error) {
	if len(in) > maxImages {
		return nil, nil, InputError(fmt.Sprintf("画像(images)は1つの発言に%d枚までにしてください(今は%d枚)", maxImages, len(in)))
	}
	var infos []ImageInfo
	var blobs [][]byte
	for i, img := range in {
		info, blob, err := c.prepareImage(ctx, img)
		var bad InputError
		if errors.As(err, &bad) {
			return nil, nil, InputError(fmt.Sprintf("%d枚目の画像: %s", i+1, bad))
		}
		if err != nil {
			return nil, nil, err
		}
		infos, blobs = append(infos, info), append(blobs, blob)
	}
	return infos, blobs, nil
}

func (c *Chat) prepareImage(ctx context.Context, in ImageInput) (info ImageInfo, blob []byte, err error) {
	if (in.SVG == "") == (in.Data == "") {
		return info, nil, InputError("svgかdataのどちらか一方を渡してください")
	}
	if strings.TrimSpace(in.Alt) != "" {
		if info.Alt, err = cleanText("絵の説明(alt)", in.Alt, maxAltLen); err != nil {
			return info, nil, err
		}
	}
	if in.SVG != "" {
		info.Type = "svg"
		blob, svg, err := cleanSVG(in.SVG)
		info.Width, info.Height, info.Heavy = svg.width, svg.height, svg.heavy
		return info, blob, err
	}
	text := in.Data
	if strings.HasPrefix(text, "data:") {
		_, text, _ = strings.Cut(text, ",")
	}
	raw, err := base64.StdEncoding.DecodeString(text) // 途中の改行は無視される
	if err != nil {
		return info, nil, InputError("dataをbase64として読めません")
	}
	// 画素に戻すとメモリを大きく使うので、サーバー全体で1枚ずつ処理する。
	select {
	case c.decoding <- struct{}{}:
		defer func() { <-c.decoding }()
	case <-ctx.Done():
		return info, nil, ctx.Err()
	}
	info.Type, info.Width, info.Height, blob, err = rewriteImage(raw)
	return info, blob, err
}

// rewriteImage は、PNGかJPEGを画素に戻して書き直す。
func rewriteImage(raw []byte) (kind string, width, height int, out []byte, err error) {
	fail := func(msg string) (string, int, int, []byte, error) { return "", 0, 0, nil, InputError(msg) }
	if len(raw) > maxImageBytes {
		return fail(fmt.Sprintf("%dMBまでにしてください(今は%.1fMB)", maxImageBytes>>20, math.Ceil(float64(len(raw))/(1<<20)*10)/10))
	}
	decodeConfig, decode := png.DecodeConfig, png.Decode
	switch {
	case bytes.HasPrefix(raw, []byte("\x89PNG\r\n\x1a\n")):
		kind = "png"
	case bytes.HasPrefix(raw, []byte("\xff\xd8\xff")):
		kind = "jpeg"
		decodeConfig, decode = jpeg.DecodeConfig, jpeg.Decode
	default:
		return fail("PNGかJPEGにしてください。SVGはsvgに文字のまま渡せます")
	}
	// 小さなファイルでも画素数は大きくできるので、戻す前に縦横を確かめる。
	cfg, err := decodeConfig(bytes.NewReader(raw))
	if err != nil {
		return fail("画像として読めません。ファイルが壊れているかもしれません")
	}
	if cfg.Width < 1 || cfg.Height < 1 || cfg.Width > maxImageSide || cfg.Height > maxImageSide {
		return fail(fmt.Sprintf("縦横%dpxまでに縮めてください(今は%d×%d)", maxImageSide, cfg.Width, cfg.Height))
	}
	img, err := decode(bytes.NewReader(raw))
	if err != nil {
		return fail("画像として読めません。ファイルが壊れているかもしれません")
	}
	var b bytes.Buffer
	if kind == "jpeg" {
		// 向きの情報もExifと一緒に消えるので、画素の方を回しておく。
		img = orient(img, exifOrientation(raw))
		err = jpeg.Encode(&b, img, &jpeg.Options{Quality: jpegQuality})
	} else {
		err = png.Encode(&b, img)
	}
	if err != nil {
		return "", 0, 0, nil, err
	}
	if b.Len() > maxStoredBytes {
		return fail(fmt.Sprintf("書き直すと%.1fMBになります。縮めるか、JPEGにしてください", math.Ceil(float64(b.Len())/(1<<20)*10)/10))
	}
	return kind, img.Bounds().Dx(), img.Bounds().Dy(), b.Bytes(), nil
}

// exifOrientation はJPEGの向きの情報(1〜8)を返す。なければ1。
func exifOrientation(b []byte) int {
	for p := 2; p+4 <= len(b) && b[p] == 0xff && b[p+1] != 0xda; {
		size := int(binary.BigEndian.Uint16(b[p+2:]))
		if size < 2 || p+2+size > len(b) {
			break
		}
		seg := b[p+4 : p+2+size]
		if b[p+1] == 0xe1 && bytes.HasPrefix(seg, []byte("Exif\x00\x00")) {
			return tiffOrientation(seg[6:])
		}
		p += 2 + size
	}
	return 1
}

func tiffOrientation(t []byte) int {
	var order binary.ByteOrder = binary.LittleEndian
	if len(t) < 8 {
		return 1
	}
	if t[0] == 'M' {
		order = binary.BigEndian
	}
	at := int64(order.Uint32(t[4:]))
	if at+2 > int64(len(t)) {
		return 1
	}
	n := int64(order.Uint16(t[at:]))
	for i := range n {
		e := at + 2 + i*12
		if e+12 > int64(len(t)) {
			break
		}
		if order.Uint16(t[e:]) == 0x0112 {
			if v := int(order.Uint16(t[e+8:])); v >= 1 && v <= 8 {
				return v
			}
			break
		}
	}
	return 1
}

// orient は、Exifの向きのとおりに画素を並べ替える。
func orient(src image.Image, o int) image.Image {
	if o <= 1 || o > 8 {
		return src
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	in := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(in, in.Bounds(), src, b.Min, draw.Src)
	dw, dh := w, h
	if o >= 5 {
		dw, dh = h, w
	}
	out := image.NewRGBA(image.Rect(0, 0, dw, dh))
	for y := range dh {
		for x := range dw {
			var sx, sy int
			switch o {
			case 2:
				sx, sy = w-1-x, y
			case 3:
				sx, sy = w-1-x, h-1-y
			case 4:
				sx, sy = x, h-1-y
			case 5:
				sx, sy = y, x
			case 6:
				sx, sy = y, h-1-x
			case 7:
				sx, sy = w-1-y, h-1-x
			case 8:
				sx, sy = w-1-y, x
			}
			copy(out.Pix[out.PixOffset(x, y):][:4], in.Pix[in.PixOffset(sx, sy):][:4])
		}
	}
	return out
}

// imageNotes は、貼った人に伝えておくこと。
func imageNotes(images []ImageInfo) (notes []string) {
	for i, img := range images {
		if img.Heavy != "" {
			notes = append(notes, fmt.Sprintf("%d枚目の絵は、画面では「タップして表示」になります。%s", i+1, img.Heavy))
		}
	}
	return notes
}

// insertImages は、発言に添えた画像の中身を書く。全体の量がquotaを超えるなら errImagesFull を返す。
func insertImages(ctx context.Context, tx *sql.Tx, id int64, blobs [][]byte, quota int64) error {
	if len(blobs) == 0 {
		return nil
	}
	var used int64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(SUM(size), 0) FROM images`).Scan(&used); err != nil {
		return err
	}
	for i, b := range blobs {
		if used += int64(len(b)); used > quota {
			return errImagesFull
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO images (message_id, n, size, data) VALUES (?, ?, ?, ?)`, id, i+1, len(b), b); err != nil {
			return err
		}
	}
	return nil
}

type ImageRef struct {
	ID int64 `json:"id" jsonschema:"画像を貼った発言の番号"`
	N  int   `json:"n,omitempty" jsonschema:"その発言の何枚目か。1から数える。既定は1"`
}

// Image は、発言に添えた画像の情報と中身を返す。
func (c *Chat) Image(ctx context.Context, ref ImageRef) (ImageInfo, []byte, error) {
	if ref.N == 0 {
		ref.N = 1
	}
	missing := InputError(fmt.Sprintf("発言%dに%d枚目の画像はありません", ref.ID, ref.N))
	msgs, err := c.store.query(ctx, `WHERE id = ?`, ref.ID)
	if err != nil {
		return ImageInfo{}, nil, err
	}
	if len(msgs) == 0 || ref.N < 1 || ref.N > len(msgs[0].Images) {
		return ImageInfo{}, nil, missing
	}
	var b []byte
	err = c.store.db.QueryRowContext(ctx, `SELECT data FROM images WHERE message_id = ? AND n = ?`, ref.ID, ref.N).Scan(&b)
	if errors.Is(err, sql.ErrNoRows) {
		return ImageInfo{}, nil, missing
	}
	return msgs[0].Images[ref.N-1], b, err
}
