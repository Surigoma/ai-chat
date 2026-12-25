package main

import (
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

// SVGは文字で書ける絵で、画像を作れないAIでも描ける。一方で、スクリプトや外部の
// 読み込みも書ける形式なので、届いたものをそのまま配らず、使ってよい要素だけを
// 読み取って書き直す。画面では<img>で表示し、配るときのCSPでもスクリプトを禁じる。

const (
	maxSVGLen          = 200_000 // バイト
	maxSVGDepth        = 100
	maxSVGCost         = 10_000 // 描く重さ。数え方はcheckSVGCostの上に書く
	maxAnimatedSVGCost = 3_000
	svgSide            = 1024 // 書き直したSVGの長い方の辺。拡大しても荒れないので、大きさはそろえる
	svgSpace           = "http://www.w3.org/2000/svg"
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
	cost     int // 描く重さ。0は未計算、-1は計算中
	points   int // 線の点の数の目安
}

// cleanSVG は、SVGを確かめて安全な形に書き直し、表示の大きさを返す。
func cleanSVG(src string) (out []byte, width, height int, err error) {
	if len(src) > maxSVGLen {
		return nil, 0, 0, InputError(fmt.Sprintf("SVGは%dKBまでにしてください(今は%dKB)", maxSVGLen/1000, len(src)/1000))
	}
	d := xml.NewDecoder(strings.NewReader(src))
	var root *svgNode
	for root == nil {
		tok, err := d.Token()
		if err != nil {
			return nil, 0, 0, svgSyntaxError(err)
		}
		if start, ok := tok.(xml.StartElement); ok {
			if start.Name.Local != "svg" || !isSVGName(start.Name) {
				return nil, 0, 0, InputError("SVGは<svg>から始めてください")
			}
			if root, err = readSVG(d, start, 0); err != nil {
				return nil, 0, 0, err
			}
		}
	}
	for {
		tok, err := d.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, 0, 0, svgSyntaxError(err)
		}
		if _, ok := tok.(xml.StartElement); ok {
			return nil, 0, 0, InputError("SVGの一番外側の要素は、<svg>1つだけにしてください")
		}
	}
	box, side, width, height, err := svgSize(root)
	if err != nil {
		return nil, 0, 0, err
	}
	if err := checkSVGCost(root, side); err != nil {
		return nil, 0, 0, err
	}
	root.attrs = append([]xml.Attr{
		svgAttr("xmlns", svgSpace), svgAttr("viewBox", box),
		svgAttr("width", strconv.Itoa(width)), svgAttr("height", strconv.Itoa(height)),
	}, root.attrs...)
	var b strings.Builder
	writeSVG(&b, root)
	return []byte(b.String()), width, height, nil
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
				// 参照の数を確かめられるよう、模様などの参照は要素の属性にだけ書かせる。
				if strings.Contains(strings.ToLower(css.String()), "url(") {
					return nil, InputError(`SVGの<style>にurl()は使えません。fill="url(#名前)"のように要素に書いてください`)
				}
				// ひとつの指定がいくつの要素に効くか分からず、重さを数えられない。
				if cssFilter.MatchString(cssComment.ReplaceAllString(css.String(), "")) {
					return nil, InputError(`SVGの<style>にfilterとmix-blend-modeは使えません。filter="url(#名前)"のように要素に書いてください`)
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
		if v := strings.ToLower(a.Value); strings.Contains(v, "href") || strings.Contains(v, "numoctaves") || strings.HasPrefix(strings.TrimSpace(v), "on") {
			return false, InputError(fmt.Sprintf("SVGの<%s>で%sは変えられません", element, a.Value))
		}
	}
	return true, checkSVGValue(a.Value)
}

var (
	cssURL   = regexp.MustCompile(`(?i)url\(\s*["']?\s*(.?)`)
	svgRef   = regexp.MustCompile(`(?i)url\(\s*["']?\s*#([^"')\s]+)`)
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

// 絵の重さは、見る人のブラウザが描くのにかかる時間の目安。要素1つを1として、参照を
// 展開した後の全体で数える。正確な時間ではなく、小さなSVGで画面が固まるのを防ぐための線引き。
//
//   - useや模様の参照は、参照先の重さを足す。10個ずつの参照を10段重ねると100億になる。
//   - フィルター、マスク、まとまりの半透明は、別の画面に描いてから重ねるので重い。
//   - フィルターの中身は、範囲の全部の画素を計算するのでさらに重い。
//   - 動く絵は、同じ計算を1コマごとに繰り返す。
const (
	layerCost    = 20
	cssFuncCost  = 30
	pathCostUnit = 200 // 線の形や文字の、この文字数ごとに1を足す
)

var svgPrimitiveCost = map[string]int{
	"feBlend": 20, "feColorMatrix": 20, "feComponentTransfer": 20, "feComposite": 20, "feDisplacementMap": 30,
	"feFlood": 20, "feGaussianBlur": 30, "feDropShadow": 40, "feMerge": 10, "feMergeNode": 10, "feOffset": 20, "feTile": 20,
	"feDiffuseLighting": 40, "feSpecularLighting": 40,
	"feTurbulence": 100, // numOctaves 1つごと
}

var (
	cssComment   = regexp.MustCompile(`(?s)/\*.*?\*/`)
	cssFilter    = regexp.MustCompile(`(?i)filter\s*:|mix-blend-mode`)
	cssAnimation = regexp.MustCompile(`(?i)@(-webkit-)?keyframes`)
	cssDash      = regexp.MustCompile(`(?i)stroke-dasharray\s*:([^;}]*)`)
	cssOpacity   = regexp.MustCompile(`(?i)opacity`)
	cssFunc      = regexp.MustCompile(`(?i)(blur|drop-shadow|brightness|contrast|grayscale|hue-rotate|invert|opacity|saturate|sepia)\(`)
)

type svgCoster struct {
	ids          map[string]*svgNode
	side         float64 // 絵の範囲の長い方の辺
	styleDash    int     // <style>で指定した点線の重さ
	animated     bool    // 動く要素か@keyframesがある
	styleOpacity bool    // <style>が、どれかのまとまりを半透明にするかもしれない
}

// checkSVGCost は、見る人のブラウザを固まらせるほど重いSVGを断る。
func checkSVGCost(root *svgNode, side float64) error {
	c := &svgCoster{ids: map[string]*svgNode{}, side: side}
	c.index(root)
	total, _, err := c.cost(root)
	if err != nil {
		return err
	}
	limit, kind := maxSVGCost, "SVG"
	if c.animated {
		limit, kind = maxAnimatedSVGCost, "動くSVG"
	}
	if total > limit {
		size := strconv.Itoa(total)
		if total > 1_000_000 {
			size = "100万以上"
		}
		return InputError(fmt.Sprintf("%sが重すぎて、見る人の画面が止まるおそれがあります(重さ%s、上限%d)。要素、useの繰り返し、フィルター、半透明の重なりを減らしてください", kind, size, limit))
	}
	return nil
}

func (c *svgCoster) index(n *svgNode) {
	for _, a := range n.attrs {
		if a.Name.Local == "id" && c.ids[a.Value] == nil {
			c.ids[a.Value] = n
		}
	}
	if isSVGAnimation(n.name) {
		c.animated = true
	}
	for _, x := range n.children {
		if n.name == "style" {
			c.animated = c.animated || cssAnimation.MatchString(x.text)
			c.styleOpacity = c.styleOpacity || cssOpacity.MatchString(x.text)
			for _, m := range cssDash.FindAllStringSubmatch(cssComment.ReplaceAllString(x.text, ""), -1) {
				c.styleDash = max(c.styleDash, c.dashCost(m[1]))
			}
		}
		c.index(x)
	}
}

// dashCost は点線の重さを返す。とても細かい点線は、1本の線が何万本もの短い線になる。
func (c *svgCoster) dashCost(s string) int {
	var sum float64
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || unicode.IsSpace(r) }) {
		if v, err := strconv.ParseFloat(strings.TrimSuffix(f, "px"), 64); err == nil && v > 0 {
			sum += v
		}
	}
	if sum <= 0 {
		return 0
	}
	return int(min(c.side/sum/100, 1<<30)) // 絵を横切る間の点の数の、100個ごとに1
}

// find は、参照(#名前)が指す要素を返す。ブラウザは名前の%表記を元の文字に戻して探す。
func (c *svgCoster) find(id string) *svgNode {
	if n := c.ids[id]; n != nil {
		return n
	}
	if s, err := url.PathUnescape(id); err == nil {
		return c.ids[s]
	}
	return nil
}

// svgDeclarations は、style属性の中の指定も1つずつの属性と同じ形にして返す。
func svgDeclarations(attrs []xml.Attr) []xml.Attr {
	var out []xml.Attr
	for _, a := range attrs {
		if a.Name.Local != "style" {
			out = append(out, a)
			continue
		}
		for d := range strings.SplitSeq(cssComment.ReplaceAllString(a.Value, ""), ";") {
			name, value, _ := strings.Cut(d, ":")
			out = append(out, svgAttr(strings.ToLower(strings.TrimSpace(name)), value))
		}
	}
	return out
}

func isSVGAnimation(name string) bool {
	return strings.HasPrefix(name, "animate") || name == "set" || name == "mpath"
}

// svgContainers は、半透明にすると中身を別の画面に描いてから重ねる要素。
var svgContainers = map[string]bool{"svg": true, "g": true, "use": true, "symbol": true, "switch": true, "text": true}

// cost は、要素の重さと、線の点の数の目安を返す。点の数は、線の点ごとに描く印(marker)に使う。
func (c *svgCoster) cost(n *svgNode) (cost, points int, err error) {
	if n.cost > 0 {
		return n.cost, n.points, nil
	}
	if n.cost < 0 {
		return 0, 0, InputError("SVGの中の参照が輪になっています")
	}
	n.cost = -1
	// 掛け算と足し算を重ねても桁あふれしないところで止める。
	const most = 1 << 30
	cost = 1 + len(n.text)/pathCostUnit
	add := func(v int) { cost = min(cost+v, most) }
	for _, x := range n.children {
		v, p, err := c.cost(x)
		if err != nil {
			return 0, 0, err
		}
		add(v)
		points = min(points+p, most)
	}
	octaves := 1.0
	layered := svgContainers[n.name] && c.styleOpacity
	type ref struct {
		attr string
		node *svgNode
	}
	var refs []ref
	for _, a := range svgDeclarations(n.attrs) {
		name, value := a.Name.Local, a.Value
		switch name {
		case "d", "points":
			points = min(points+len(value)/4+1, most)
			add(len(value) / pathCostUnit)
		case "numOctaves":
			if f, err := strconv.ParseFloat(strings.TrimSpace(value), 64); err == nil && f > 1 {
				octaves = min(f, 1000)
			}
		case "stroke-dasharray":
			add(c.dashCost(value))
		case "opacity":
			layered = layered || svgContainers[n.name]
		case "filter", "mask", "clip-path", "mix-blend-mode", "isolation":
			layered = true
		case "attributeName":
			add(layerCost / 2) // 半透明の具合などを動かすと、1コマごとに重ね直す
		case "href":
			// 動きを付ける要素は親を指すことがある。描く数は増えないので数えない。
			if x := c.find(value[1:]); x != nil && !isSVGAnimation(n.name) {
				v, p, err := c.cost(x)
				if err != nil {
					return 0, 0, err
				}
				add(v)
				points = min(points+p, most)
			}
		}
		add(len(cssFunc.FindAllString(value, -1)) * cssFuncCost)
		for _, m := range svgRef.FindAllStringSubmatch(value, -1) {
			if x := c.find(m[1]); x != nil {
				refs = append(refs, ref{name, x})
			}
		}
	}
	if n.name != "" {
		add(c.styleDash)
	}
	inside := cost // 中身の要素の数の目安。親に書いた模様や印は、中身の1つずつに効く
	if layered {
		add(layerCost)
	}
	add(int(float64(svgPrimitiveCost[n.name]) * math.Ceil(octaves)))
	for _, r := range refs {
		v, _, err := c.cost(r.node)
		if err != nil {
			return 0, 0, err
		}
		switch {
		case strings.HasPrefix(r.attr, "marker"):
			v = min(v*max(points, 1), most)
		case r.attr == "fill" || r.attr == "stroke":
			v = min(v*inside, most)
		}
		add(v)
	}
	n.cost, n.points = cost, points
	return cost, points, nil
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
