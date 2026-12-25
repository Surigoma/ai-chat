package main

import (
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"regexp"
	"strconv"
	"strings"
)

// SVGは文字で書ける絵で、画像を作れないAIでも描ける。一方で、スクリプトや外部の
// 読み込みも書ける形式なので、届いたものをそのまま配らず、使ってよい要素だけを
// 読み取って書き直す。画面では<img>で表示し、配るときのCSPでもスクリプトを禁じる。

const (
	maxSVGLen   = 300_000 // バイト
	maxSVGDepth = 100
	svgSide     = 1024 // 書き直したSVGの長い方の辺。拡大しても荒れないので、大きさはそろえる
	svgSpace    = "http://www.w3.org/2000/svg"
)

var svgElements = map[string]bool{}

func init() {
	for name := range strings.FieldsSeq(`svg g defs title desc symbol use switch style
		path rect circle ellipse line polyline polygon text tspan textPath
		linearGradient radialGradient stop pattern clipPath mask marker
		animate animateTransform animateMotion mpath set
		filter feBlend feColorMatrix feComponentTransfer feComposite feDiffuseLighting
		feDisplacementMap feDistantLight feDropShadow feFlood feFuncA feFuncB feFuncG feFuncR feGaussianBlur
		feMerge feMergeNode feOffset fePointLight feSpecularLighting feSpotLight feTile feTurbulence`) {
		svgElements[name] = true
	}
}

type svgNode struct {
	name     string // 空なら文字
	text     string
	attrs    []xml.Attr
	children []*svgNode
	drawing  *svgDrawing // 描く重さ。svgcost.goで求める
	extra    []xml.Attr  // <style>の@keyframesと、動く要素が変える値
}

// svgInfo は、書き直したSVGについて分かったこと。
type svgInfo struct {
	width, height int
	heavy         string // 空でなければ、押すまで描かない理由
}

// cleanSVG は、SVGを確かめて安全な形に書き直す。
func cleanSVG(src string) (out []byte, info svgInfo, err error) {
	if len(src) > maxSVGLen {
		return nil, info, InputError(fmt.Sprintf("SVGは%dKBまでにしてください(今は%.1fKB)", maxSVGLen/1000, math.Ceil(float64(len(src))/100)/10))
	}
	d := xml.NewDecoder(strings.NewReader(src))
	var root *svgNode
	for root == nil {
		tok, err := d.Token()
		if err != nil {
			return nil, info, svgSyntaxError(err)
		}
		if start, ok := tok.(xml.StartElement); ok {
			if start.Name.Local != "svg" || !isSVGName(start.Name) {
				return nil, info, InputError("SVGは<svg>から始めてください")
			}
			if root, err = readSVG(d, start, 0); err != nil {
				return nil, info, err
			}
		}
	}
	for {
		tok, err := d.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, info, svgSyntaxError(err)
		}
		if _, ok := tok.(xml.StartElement); ok {
			return nil, info, InputError("SVGの一番外側の要素は、<svg>1つだけにしてください")
		}
	}
	box, side, width, height, err := svgSize(root)
	if err != nil {
		return nil, info, err
	}
	info.width, info.height = width, height
	if info.heavy, err = weighSVG(root, side); err != nil {
		return nil, info, err
	}
	root.attrs = append([]xml.Attr{
		svgAttr("xmlns", svgSpace), svgAttr("viewBox", box),
		svgAttr("width", strconv.Itoa(width)), svgAttr("height", strconv.Itoa(height)),
	}, root.attrs...)
	var b strings.Builder
	writeSVG(&b, root)
	return []byte(b.String()), info, nil
}

func svgAttr(name, value string) xml.Attr {
	return xml.Attr{Name: xml.Name{Local: name}, Value: value}
}

func isSVGName(n xml.Name) bool { return n.Space == "" || n.Space == svgSpace }

func svgSyntaxError(err error) error {
	var s *xml.SyntaxError
	if errors.As(err, &s) {
		return InputError(fmt.Sprintf("SVGをXMLとして読めません(%d行目: %s)", s.Line, s.Msg))
	}
	if errors.Is(err, io.EOF) {
		return InputError("SVGが空です。<svg>から始めてください")
	}
	return InputError("SVGをXMLとして読めません: " + err.Error())
}

// readSVG は要素を1つ読む。使えないSVGの要素は、直せるように理由を返す。描画ソフトが
// 付けるほかの名前空間の要素とmetadataは、絵に関係しないので黙って外す。
func readSVG(d *xml.Decoder, start xml.StartElement, depth int) (*svgNode, error) {
	if depth > maxSVGDepth {
		return nil, InputError(fmt.Sprintf("SVGの入れ子は%d段までにしてください", maxSVGDepth))
	}
	if name := start.Name.Local; name == "feMorphology" || name == "feConvolveMatrix" {
		return nil, InputError(fmt.Sprintf("SVGに<%s>は使えません。描くのが重く、見る人の画面が止まるおそれがあります。文字や図形の縁取りはstrokeで描けます", name))
	}
	if !svgElements[start.Name.Local] {
		return nil, InputError(fmt.Sprintf("SVGに<%s>は使えません。図形、文字、グラデーションなどで描いてください", start.Name.Local))
	}
	n := &svgNode{name: start.Name.Local}
	for _, a := range start.Attr {
		keep, err := cleanSVGAttr(&a, n.name)
		if err != nil {
			return nil, err
		}
		if keep {
			n.attrs = append(n.attrs, a)
		}
	}
	for {
		tok, err := d.Token()
		if err != nil {
			return nil, svgSyntaxError(err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if !isSVGName(t.Name) || t.Name.Local == "metadata" {
				if err := d.Skip(); err != nil {
					return nil, svgSyntaxError(err)
				}
				continue
			}
			c, err := readSVG(d, t, depth+1)
			if err != nil {
				return nil, err
			}
			n.children = append(n.children, c)
		case xml.CharData:
			n.children = append(n.children, &svgNode{text: string(t)})
		case xml.EndElement:
			if n.name == "style" {
				var css strings.Builder
				for _, c := range n.children {
					css.WriteString(c.text)
				}
				if err := checkSVGValue(css.String()); err != nil {
					return nil, err
				}
			}
			return n, nil
		}
	}
}

func cleanSVGAttr(a *xml.Attr, element string) (keep bool, err error) {
	switch a.Name.Space {
	case "":
	case "xlink", "http://www.w3.org/1999/xlink":
		if a.Name.Local != "href" {
			return false, nil
		}
	case "xml", "http://www.w3.org/XML/1998/namespace":
		if a.Name.Local != "space" {
			return false, nil
		}
		a.Name = xml.Name{Local: "xml:space"}
	default:
		return false, nil
	}
	a.Name.Space = ""
	name := strings.ToLower(a.Name.Local)
	switch {
	case name == "xmlns":
		return false, nil
	case strings.HasPrefix(name, "on"):
		return false, InputError(fmt.Sprintf("SVGに%sは使えません。スクリプトは動かせません", a.Name.Local))
	case name == "id" && strings.Contains(a.Value, ";"):
		return false, InputError("SVGのidに「;」は使えません")
	case name == "href":
		a.Value = strings.TrimSpace(a.Value)
		if !strings.HasPrefix(a.Value, "#") {
			return false, InputError(`SVGのhrefは、同じSVGの中の要素(#名前)だけを指せます。外部の画像やリンクは使えません`)
		}
	case name == "attributename":
		if v := strings.ToLower(a.Value); strings.Contains(v, "href") || strings.HasPrefix(strings.TrimSpace(v), "on") {
			return false, InputError(fmt.Sprintf("SVGの<%s>で%sは変えられません", element, a.Value))
		}
	}
	return true, checkSVGValue(a.Value)
}

var (
	cssURL   = regexp.MustCompile(`(?i)url\(\s*["']?\s*(.?)`)
	cssLoads = []string{"@import", "@font-face", "@namespace", "image-set(", "src(", "javascript:", "expression("}
)

// checkSVGValue は、属性かCSSに外部を読み込む書き方がないことを確かめる。
func checkSVGValue(s string) error {
	if strings.Contains(s, `\`) {
		return InputError(`SVGの属性と<style>に「\」は使えません`)
	}
	lower := strings.ToLower(s)
	for _, w := range cssLoads {
		if strings.Contains(lower, w) {
			return InputError(fmt.Sprintf("SVGに%sは使えません。外部のものは読み込めません", w))
		}
	}
	for _, m := range cssURL.FindAllStringSubmatch(s, -1) {
		if m[1] != "#" {
			return InputError("SVGのurl()は、同じSVGの中の要素(#名前)だけを指せます")
		}
	}
	return nil
}

// svgSize は、絵の範囲(viewBox)と表示の大きさを決め、元の指定を根元から外す。
// 大きさが分からないと、画面で読み込む前の場所を取れない。
func svgSize(root *svgNode) (box string, side float64, width, height int, err error) {
	var view, w, h string
	rest := root.attrs[:0]
	for _, a := range root.attrs {
		switch a.Name.Local {
		case "viewBox":
			view = a.Value
		case "width":
			w = a.Value
		case "height":
			h = a.Value
		case "x", "y":
		default:
			rest = append(rest, a)
		}
	}
	root.attrs = rest
	number := func(s string) float64 {
		f, err := strconv.ParseFloat(strings.TrimSuffix(strings.TrimSpace(s), "px"), 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return 0
		}
		return f
	}
	var bw, bh float64
	if f := strings.FieldsFunc(view, func(r rune) bool { return r == ',' || r == ' ' || r == '\n' || r == '\t' || r == '\r' }); len(f) == 4 {
		box, bw, bh = strings.Join(f, " "), number(f[2]), number(f[3])
	} else if view == "" {
		bw, bh = number(w), number(h)
		box = fmt.Sprintf("0 0 %g %g", bw, bh)
	}
	if !(bw > 0 && bh > 0) {
		return "", 0, 0, 0, InputError(`SVGの<svg>に、絵の範囲をviewBox="0 0 幅 高さ"の形で付けてください`)
	}
	side = max(bw, bh)
	scale := svgSide / side
	return box, side, max(1, int(math.Round(bw*scale))), max(1, int(math.Round(bh*scale))), nil
}

func writeSVG(b *strings.Builder, n *svgNode) {
	if n.name == "" {
		xml.EscapeText(b, []byte(n.text))
		return
	}
	b.WriteString("<" + n.name)
	for _, a := range n.attrs {
		b.WriteString(" " + a.Name.Local + `="`)
		xml.EscapeText(b, []byte(a.Value))
		b.WriteString(`"`)
	}
	if len(n.children) == 0 {
		b.WriteString("/>")
		return
	}
	b.WriteString(">")
	for _, c := range n.children {
		writeSVG(b, c)
	}
	b.WriteString("</" + n.name + ">")
}
