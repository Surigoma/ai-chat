package main

import (
	"cmp"
	"encoding/xml"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// 小さなSVGでも、フィルターや参照を重ねると、見る人の画面を何十秒も止められる。発言は
// 消せないので、部屋を開くたびに起きる。そこで、描く重さを見積もって3つに分ける。
//
//   - 安全だと分かっている書き方(svgsimple.go)だけでできた軽い絵は、そのまま表示する。
//   - ほかの絵は「タップして表示」にし、押した人の画面でだけ描く。
//   - 重すぎる絵は、理由を付けて断る。
//
// 重さ1は、4コアのPCのブラウザ(GPUなし)でおよそ0.1ミリ秒。クラウドのブラウザで測った
// 時間と、同じ描画の部品(Skia)で測った比から決めた。
const (
	maxSVGCost         = 15_000
	maxAnimatedSVGCost = 8_000 // 動く絵は、同じ計算を1コマごとに繰り返す
	autoSVGCost        = 3_000 // これを超えると「タップして表示」
	autoAnimatedCost   = 500
	maxCSSDecls        = 2_000
	maxDeclChecks      = 400_000 // 指定と要素の組み合わせの数。長い値は20文字ごとに1つと数える。確かめる側のサーバーを守る
)

// 重さの内訳。断るときに、何を減らせばよいかを伝える。
const (
	costShape  = iota // 図形と文字。useの繰り返しを含む
	costPoints        // 線の点
	costDash          // 点線
	costFilter        // フィルター
	costLayer         // 半透明やマスクの重なり
	costPaint         // 模様、グラデーション、印
	costKinds
)

var costLabels = [costKinds]string{"図形や文字(useの繰り返しを含む)", "線の点の数", "点線の細かさ", "フィルター", "半透明やマスクの重なり", "模様・グラデーション・印"}

type svgCost [costKinds]float64

const costMost = 1e12 // 足し算と掛け算を重ねても無限大にならないところで止める

func (c *svgCost) add(kind int, v float64) {
	if math.IsNaN(v) { // 計算できなかったものは、軽いとみなさない
		v = costMost
	}
	c[kind] = min(c[kind]+max(v, 0), costMost)
}

func (c *svgCost) merge(o svgCost) {
	for i, v := range o {
		c.add(i, v)
	}
}

func (c svgCost) total() (n float64) {
	for _, v := range c {
		n += v
	}
	return n
}

// String は、重さと、多い順の内訳を返す。
func (c svgCost) String() string {
	number := func(n float64) string {
		if n > 1_000_000 {
			return "100万以上"
		}
		return strconv.Itoa(int(math.Ceil(n)))
	}
	kinds := []int{0, 1, 2, 3, 4, 5}
	slices.SortStableFunc(kinds, func(a, b int) int { return cmp.Compare(c[b], c[a]) })
	var parts []string
	for _, k := range kinds[:3] {
		if c[k]*10 >= c.total() {
			parts = append(parts, costLabels[k]+" "+number(c[k]))
		}
	}
	return fmt.Sprintf("重さ%s。内訳は%s", number(c.total()), strings.Join(parts, "、"))
}

// svgDrawing は、要素とその中身を、参照を展開して描いたときの量。
type svgDrawing struct {
	ready  bool // falseは計算中
	cost   svgCost
	full   svgCost // 絵の全面まで拡大されたときの重さ
	shapes float64 // 描く図形の数。親に書いた塗りや点線は、中身の1つずつに効く
	points float64 // 線の点の数。印(marker)は点ごとに描く
	length float64 // 線の長さの合計。点線の数を求めるのに使う
	box    svgBox  // 塗る範囲
	text   bool    // 文字を含むか
	defs   bool    // 印や模様など、ほかから参照して描くものを含むか
	nest   float64 // フィルターの入れ子の段数
}

// add は、描く範囲の広さに合わせた重さと、全面に広がったときの重さを足す。
func (d *svgDrawing) add(kind int, v, full float64) {
	d.cost.add(kind, v)
	d.full.add(kind, max(v, full))
}

// svgBox は、図形を囲む四角。分からなければ、絵の全面とみなす。
type svgBox struct {
	x0, y0, x1, y1 float64
	sized          bool // 大きさが分かる
	placed         bool // 位置も分かるので、ほかの図形とまとめて囲める
}

func (b *svgBox) include(o svgBox, first bool) {
	switch {
	case first:
		*b = o
	case b.placed && o.placed:
		b.x0, b.y0, b.x1, b.y1 = min(b.x0, o.x0), min(b.y0, o.y0), max(b.x1, o.x1), max(b.y1, o.y1)
	default:
		*b = svgBox{}
	}
}

type svgWeigher struct {
	ids      map[string]*svgNode
	css      map[string][]xml.Attr // 「#名前」「.名前」「要素名」、すべてに効くものは「*」
	frames   []xml.Attr            // @keyframesの中の指定
	side     float64               // 絵の範囲の長い方の辺
	percent  float64               // 割合の指定が指しうる、一番大きい辺
	font     float64               // 一番大きい文字の大きさ
	margin   float64               // 線の太さで、図形より外へはみ出す幅
	points   float64               // 線の点の数の合計
	unsized  bool                  // 線の太さが分からず、図形の大きさを信じられない
	animated bool
	unknown  string // 重さを見積もれない書き方
	checks   int
	vars     map[string]bool // CSSの変数(--名前)が、いつも色か
	preludes []cssPrelude    // <style>の { の前の文字
	oddCSS   bool            // <style>の書き方が読めない
	funcs    map[string]called
	paths    map[string]measured // <style>のdは、同じ値がいくつもの要素に効く
}

// calls は、値の中に計算式があるかと、url()が指す名前を返す。
func (w *svgWeigher) calls(value string) (formula bool, ids []string) {
	f, ok := w.funcs[value]
	if !ok {
		f.formula = cssMath.MatchString(value)
		for _, m := range svgRef.FindAllStringSubmatch(value, -1) {
			f.ids = append(f.ids, m[1])
		}
		w.funcs[value] = f
	}
	return f.formula, f.ids
}

type called struct {
	formula bool
	ids     []string
}

type measured struct {
	points, length float64
	box            svgBox
}

func (w *svgWeigher) path(d string) (points, length float64, box svgBox) {
	m, ok := w.paths[d]
	if !ok {
		m.points, m.length, m.box = measurePath(d)
		w.paths[d] = m
	}
	return m.points, m.length, m.box
}

// weighSVG は、描く重さを見積もる。重すぎるなら誤りを、押すまで描かないほうがよければその理由を返す。
func weighSVG(root *svgNode, side float64) (heavy string, err error) {
	w := &svgWeigher{ids: map[string]*svgNode{}, css: map[string][]xml.Attr{}, paths: map[string]measured{}, funcs: map[string]called{}, vars: map[string]bool{}, side: side, percent: side}
	if err := w.index(root); err != nil {
		return "", err
	}
	w.spread(root, nil)
	if err := w.measure(root); err != nil {
		return "", err
	}
	d, err := w.weigh(root)
	if err != nil {
		return "", err
	}
	// セレクターを照らし合わせる手間。同じ要素に効く指定が多いほどかかる。
	d.cost.add(costShape, float64(w.checks)/200)
	limit, auto, kind := float64(maxSVGCost), float64(autoSVGCost), "SVG"
	if w.animated {
		limit, auto, kind = maxAnimatedSVGCost, autoAnimatedCost, "動くSVG"
	}
	switch total := d.cost.total(); {
	case total > limit:
		return "", InputError(fmt.Sprintf("%sが重すぎて、見る人の画面が止まるおそれがあります(%s。上限%.0f)。内訳の多いものを減らしてください", kind, d.cost, limit))
	case w.unknown != "":
		return fmt.Sprintf("すぐに表示してよいと分かっている書き方のほかのもの(%s)があります", w.unknown), nil
	case total > auto:
		return fmt.Sprintf("%s。すぐに表示するのは、%sでは%.0fまで", d.cost, kind, auto), nil
	}
	if what := w.complicated(root); what != "" {
		return fmt.Sprintf("すぐに表示してよいと分かっている書き方のほかのもの(%s)があります", what), nil
	}
	return "", nil
}

func (w *svgWeigher) doubt(what string) {
	if w.unknown == "" {
		w.unknown = what
	}
}

// index は、名前の付いた要素と<style>の指定を集める。
func (w *svgWeigher) index(n *svgNode) error {
	for _, a := range n.attrs {
		switch a.Name.Local {
		case "id":
			if w.ids[a.Value] == nil {
				w.ids[a.Value] = n
			}
		case "d":
			p, _, _ := w.path(a.Value)
			w.points += p
		case "points":
			p, _, _ := measurePoints(a.Value)
			w.points += p
		case "style":
			css, err := stripComments(a.Value)
			if err != nil {
				return err
			}
			for d := range strings.SplitSeq(css, ";") {
				if name, value, ok := strings.Cut(d, ":"); ok {
					w.noteVar(name, value)
				}
			}
		case "viewBox": // 中の<svg>や<symbol>では、割合が指す大きさが変わる
			p := pathReader{s: a.Value}
			for {
				v, ok := p.number()
				if !ok {
					break
				}
				w.percent = max(w.percent, v)
			}
		}
	}
	if n.name == "style" {
		var css strings.Builder
		for _, c := range n.children {
			css.WriteString(c.text)
		}
		if err := w.readCSS(css.String()); err != nil {
			return err
		}
	}
	w.animated = w.animated || isSVGAnimation(n.name)
	for _, c := range n.children {
		if err := w.index(c); err != nil {
			return err
		}
	}
	return nil
}

func isSVGAnimation(name string) bool {
	return strings.HasPrefix(name, "animate") || name == "set" || name == "mpath"
}

// spread は、動く要素が変える値を、変えられる側の要素の指定に加える。小さな値から
// 重い値へ動かす書き方も、はじめから重い値で書いたのと同じに数える。
func (w *svgWeigher) spread(n, parent *svgNode) {
	if isSVGAnimation(n.name) {
		target := parent
		var name, kind string
		var values []string
		for _, a := range n.attrs {
			switch a.Name.Local {
			case "href":
				target = w.find(a.Value)
			case "attributeName":
				name = strings.TrimSpace(a.Value)
			case "values", "from", "to", "by":
				values = append(values, strings.Split(a.Value, ";")...)
			case "type":
				kind = strings.TrimSpace(a.Value)
			}
		}
		if target != nil && n.name == "animateMotion" {
			target.extra = append(target.extra, svgAttr("transform", "translate(0)"))
		}
		if target != nil && n.name == "animateTransform" {
			for _, v := range values {
				target.extra = append(target.extra, svgAttr("transform", cmp.Or(kind, "translate")+"("+strings.TrimSpace(v)+")"))
			}
		}
		if target != nil && n.name != "animateTransform" && name != "" {
			if name != "pathLength" && name != "numOctaves" && !animatable[name] && !cssKnown[name] {
				w.doubt("動く" + name)
			}
			for _, v := range values {
				if strings.TrimSpace(v) != "" {
					target.extra = append(target.extra, svgAttr(name, v))
				}
			}
		}
	}
	for _, c := range n.children {
		w.spread(c, n)
	}
}

// measure は、線の太さと文字の大きさの、一番大きいものを求める。どちらも親から
// 受け継がれるので、絵の全体で1つにする。
func (w *svgWeigher) measure(root *svgNode) error {
	stroke, miter := 1.0, 4.0
	w.font = 16
	look := func(a xml.Attr) {
		switch a.Name.Local {
		case "stroke-width":
			f, unit := splitUnit(strings.ToLower(a.Value))
			stroke = max(stroke, f)
			w.unsized = w.unsized || (unit != "" && unit != "px")
		case "font-size", "font":
			// emや%、largerは、入れ子にするといくらでも大きくなる。
			v := strings.ToLower(a.Value)
			f, unit := splitUnit(v)
			if a.Name.Local == "font" {
				unit = ""
				for _, s := range anyNumber.FindAllString(v, -1) {
					x, _ := strconv.ParseFloat(s, 64)
					f = max(f, x)
				}
			}
			if (unit != "" && unit != "px") || (a.Name.Local == "font" && cssUnit.MatchString(v)) {
				f = math.Inf(1)
			}
			w.font = max(w.font, f)
		case "stroke-miterlimit":
			f, _ := splitUnit(a.Value)
			miter = max(miter, f)
		}
	}
	for _, rules := range w.css {
		for _, a := range rules {
			look(a)
		}
	}
	for _, a := range w.frames {
		look(a)
	}
	var walk func(n *svgNode) error
	walk = func(n *svgNode) error {
		for _, a := range n.attrs {
			look(a)
			if a.Name.Local == "style" {
				css, err := stripComments(a.Value)
				if err != nil {
					return err
				}
				for d := range strings.SplitSeq(css, ";") {
					if name, value, ok := strings.Cut(d, ":"); ok {
						look(svgAttr(strings.ToLower(strings.TrimSpace(name)), value))
					}
				}
			}
		}
		for _, a := range n.extra {
			look(a)
		}
		for _, c := range n.children {
			if err := walk(c); err != nil {
				return err
			}
		}
		return nil
	}
	err := walk(root)
	w.margin = stroke * miter / 2
	return err
}

var (
	transformFunc = regexp.MustCompile(`([a-z0-9]+)\s*\(([^()]*)\)`)
	anyNumber     = regexp.MustCompile(`[+-]?(\d+\.?\d*|\.\d+)(e[+-]?\d+)?`)
)

// enlarges は、transformが図形を大きくしうるかを返す。
func enlarges(v string) bool {
	if v = strings.TrimSpace(v); v == "" || v == "none" {
		return false
	}
	found := transformFunc.FindAllStringSubmatch(v, -1)
	if len(found) == 0 {
		return true
	}
	for _, m := range found {
		var f []float64
		for _, s := range anyNumber.FindAllString(m[2], -1) {
			x, _ := strconv.ParseFloat(s, 64)
			f = append(f, math.Abs(x))
		}
		switch m[1] {
		case "translate", "translatex", "translatey", "rotate":
		case "scale", "scalex", "scaley":
			if len(f) == 0 || slices.Max(f) > 1 || strings.Contains(m[2], "%") {
				return true
			}
		case "matrix":
			if len(f) != 6 || math.Hypot(f[0], f[1]) > 1.001 || math.Hypot(f[2], f[3]) > 1.001 {
				return true
			}
		default:
			return true
		}
	}
	return false
}

// area は、塗る範囲が絵の全面に占める割合を返す。growは、元の大きさに対する倍率。
func (w *svgWeigher) area(b svgBox, grow, extra float64) float64 {
	if !b.sized || w.unsized {
		return 1
	}
	if b.x1 < b.x0 || b.y1 < b.y0 { // 何も描かない
		return 0
	}
	width := (b.x1-b.x0+2*w.margin)*grow + extra
	height := (b.y1-b.y0+2*w.margin)*grow + extra
	return min(width/w.side, 1) * min(height/w.side, 1)
}

// find は、参照(#名前)が指す要素を返す。ブラウザは名前の%表記を元の文字に戻して探す。
func (w *svgWeigher) find(ref string) *svgNode {
	id := strings.TrimPrefix(ref, "#")
	if n := w.ids[id]; n != nil {
		return n
	}
	if s, err := url.PathUnescape(id); err == nil {
		return w.ids[s]
	}
	return nil
}

func svgSet(names string) map[string]bool {
	m := map[string]bool{}
	for name := range strings.FieldsSeq(names) {
		m[name] = true
	}
	return m
}

var (
	// cssKnown は、重さの数え方が分かっているか、描く重さに響かないCSSの指定。
	// ここにない指定のある絵は、軽いとみなさない。
	cssKnown = svgSet(`fill stroke stroke-width stroke-linecap stroke-linejoin stroke-miterlimit stroke-dasharray stroke-dashoffset
		opacity fill-opacity stroke-opacity stop-color stop-opacity flood-color flood-opacity lighting-color color
		fill-rule clip-rule paint-order vector-effect shape-rendering text-rendering color-interpolation color-interpolation-filters
		font font-family font-size font-style font-weight font-variant font-stretch letter-spacing word-spacing line-height
		text-anchor text-align text-decoration dominant-baseline alignment-baseline baseline-shift white-space direction writing-mode
		transform transform-origin transform-box rotate translate scale display visibility overflow enable-background
		filter mask clip-path mix-blend-mode isolation marker marker-start marker-mid marker-end
		cx cy r rx ry x y width height d will-change pointer-events cursor user-select
		background background-color max-width max-height min-width min-height margin padding border-radius
		animation animation-name animation-duration animation-delay animation-direction animation-fill-mode
		animation-iteration-count animation-timing-function animation-play-state`)
	// animatable は、動かしても重さの数え方が変わらない属性。
	animatable = svgSet(`x1 y1 x2 y2 fx fy offset points stdDeviation dx dy baseFrequency seed scale startOffset
		gradientTransform patternTransform viewBox radius slope intercept rotate textLength azimuth elevation surfaceScale`)
	svgShapes     = svgSet(`path rect circle ellipse line polyline polygon text tspan textPath`)
	sized         = svgSet(`rect circle ellipse line`)     // 大きさの指定から線の長さを求める図形
	svgReferred   = svgSet(`marker pattern mask clipPath`) // ほかの要素から参照して描く
	svgPaints     = svgSet(`fill stroke color stop-color flood-color background background-color`)
	svgSources    = svgSet(`SourceGraphic SourceAlpha BackgroundImage BackgroundAlpha FillPaint StrokePaint`)
	svgContainers = svgSet(`svg g use symbol switch text`) // 半透明にすると、中身を別の画面に描いてから重ねる

	svgPrimitiveCost = map[string]float64{
		"feBlend": 20, "feColorMatrix": 20, "feComponentTransfer": 20, "feComposite": 20, "feDisplacementMap": 30,
		"feFlood": 10, "feGaussianBlur": 80, "feDropShadow": 90, "feMerge": 10, "feMergeNode": 10, "feOffset": 10, "feTile": 20,
		"feDiffuseLighting": 40, "feSpecularLighting": 40,
		"feTurbulence": 40, // numOctaves 1つごと
	}

	svgRef  = regexp.MustCompile(`(?i)url\(\s*["']?\s*#([^"')\s]+)`)
	cssMath = regexp.MustCompile(`(?i)\b(calc|var|env|attr|min|max|clamp|if)\(`)
	cssFunc = regexp.MustCompile(`(?i)(blur|drop-shadow|brightness|contrast|grayscale|hue-rotate|invert|opacity|saturate|sepia)\(`)
	cssUnit = regexp.MustCompile(`(?i)\d(em|rem|ex|ch|vw|vh|vmin|vmax|cm|mm|in|pt|pc|q|%)\b`)
)

const (
	nestCost    = 50
	layerCost   = 10
	paintCost   = 4   // グラデーションや模様で塗るときに足す
	minArea     = .02 // 小さくても、フィルターや重なりには手間がかかる
	cssFuncCost = 80
)

// readCSS は<style>を読み、どの要素に効きうるかで分ける。子孫などの条件は見ずに、
// 一番右の名前だけで決めるので、実際より広く効くとみなすことはあっても、狭くはならない。
func (w *svgWeigher) readCSS(css string) error {
	css, err := stripComments(css)
	if err != nil {
		return err
	}
	var stack []string // 開いている { の前の文字
	total := 0
	start := 0
	for i := range len(css) {
		switch css[i] {
		case '{':
			prelude := strings.TrimSpace(css[start:i])
			parent := ""
			if len(stack) > 0 {
				parent = stack[len(stack)-1]
			}
			w.preludes = append(w.preludes, cssPrelude{prelude, parent, len(stack)})
			stack = append(stack, prelude)
		case ';', '}':
			name, value, ok := strings.Cut(css[start:i], ":")
			if ok && len(stack) > 0 {
				if (strings.Count(value, `"`)+strings.Count(value, "'"))%2 != 0 {
					return InputError("SVGの<style>の引用符の中に「;」「{」「}」は使えません")
				}
				if total++; total > maxCSSDecls {
					return InputError(fmt.Sprintf("SVGの<style>の指定は%d個までにしてください", maxCSSDecls))
				}
				w.noteVar(name, value)
				w.addRule(stack, w.declare(name, value))
			} else if strings.TrimSpace(css[start:i]) != "" {
				w.oddCSS = true
			}
			if css[i] == '}' {
				if len(stack) == 0 {
					w.oddCSS = true
				} else {
					stack = stack[:len(stack)-1]
				}
			}
		default:
			continue
		}
		start = i + 1
	}
	if len(stack) > 0 || strings.TrimSpace(css[start:]) != "" {
		w.oddCSS = true
	}
	return nil
}

// stripComments は、CSSのコメントを除く。引用符とurl()の中ではコメントにならないので、
// そこに書かれたものは、読み違えて重い指定を見落とさないよう断る。
func stripComments(css string) (string, error) {
	if !strings.Contains(css, "/*") {
		return css, nil
	}
	var b strings.Builder
	for i := 0; i < len(css); {
		switch rest := css[i:]; {
		case strings.HasPrefix(rest, "/*"):
			end := strings.Index(rest[2:], "*/")
			if end < 0 {
				return b.String(), nil
			}
			i += end + 4
		case rest[0] == '"' || rest[0] == '\'' || len(rest) > 4 && strings.EqualFold(rest[:4], "url(") && !strings.ContainsAny(strings.TrimSpace(rest[4:])[:1], `"'`):
			open, end := 1, string(rest[0])
			if rest[0] != '"' && rest[0] != '\'' {
				open, end = 4, ")"
			}
			n := strings.Index(rest[open:], end)
			if n < 0 {
				n = len(rest) - open - len(end)
			}
			if strings.Contains(rest[:open+n], "/*") {
				return "", InputError("SVGのCSSの引用符とurl()の中に「/*」は使えません")
			}
			b.WriteString(rest[:open+n+len(end)])
			i += open + n + len(end)
		default:
			b.WriteByte(rest[0])
			i++
		}
	}
	return b.String(), nil
}

func (w *svgWeigher) addRule(stack []string, a xml.Attr) {
	selector := "*"
	for i := len(stack) - 1; i >= 0; i-- {
		at := strings.ToLower(stack[i])
		if strings.HasPrefix(at, "@") {
			if strings.Contains(at, "keyframes") {
				w.animated = true
				w.frames = append(w.frames, a)
				return
			}
			continue
		}
		if selector == "*" {
			selector = stack[i]
		}
	}
	for _, key := range cssKeys(selector) {
		w.css[key] = append(w.css[key], a)
	}
}

// cssKeys は、セレクターが効きうる要素の名前を返す。読めないものは、すべてに効くとみなす。
func cssKeys(selector string) []string {
	if strings.ContainsAny(selector, `[&"'|@`) || strings.Contains(selector, ":is(") || strings.Contains(selector, ":where(") {
		return []string{"*"}
	}
	depth := 0
	selector = strings.Map(func(r rune) rune { // かっこの中を除く
		switch {
		case r == '(':
			depth++
		case r == ')':
			depth--
		case depth == 0:
			return r
		}
		return -1
	}, selector)
	var keys []string
	for part := range strings.SplitSeq(selector, ",") {
		f := strings.FieldsFunc(part, func(r rune) bool { return strings.ContainsRune(" \t\r\n\f>+~", r) })
		key := "*"
		if len(f) > 0 {
			last, _, _ := strings.Cut(f[len(f)-1], ":")
			// 「path.a#b」のように続くときは、一番狭い条件で決める。
			if i := strings.LastIndex(last, "#"); i >= 0 {
				key, _, _ = strings.Cut(last[i:], ".")
			} else if i := strings.LastIndex(last, "."); i >= 0 {
				key = last[i:]
			} else if last != "" {
				key = last
			}
		}
		keys = append(keys, key)
	}
	return keys
}

// declare は、CSSの指定を属性と同じ形にし、重さを見積もれないものに印を付ける。
func (w *svgWeigher) declare(name, value string) xml.Attr {
	name = strings.ToLower(strings.TrimSpace(name))
	value = strings.TrimSpace(value)
	if i := strings.LastIndex(strings.ToLower(value), "!important"); i >= 0 {
		value = strings.TrimSpace(value[:i])
	}
	if !cssKnown[name] && !strings.HasPrefix(name, "-inkscape-") && !strings.HasPrefix(name, "-webkit-animation") && !strings.HasPrefix(name, "--") {
		w.doubt(name)
	}
	if strings.ContainsAny(value, `"'`) && !strings.HasPrefix(name, "font") && !strings.Contains(strings.ToLower(value), "url(") && name != "d" {
		w.doubt(name)
	}
	if name == "d" {
		value = strings.Trim(strings.TrimSuffix(strings.TrimPrefix(value, "path("), ")"), `"' `)
	}
	return svgAttr(name, value)
}

// declarations は、要素に効きうる指定を、属性、style、<style>、動きの順に集める。
func (w *svgWeigher) declarations(n *svgNode) ([]xml.Attr, error) {
	var out []xml.Attr
	out = append(out, w.css["*"]...)
	out = append(out, w.css[n.name]...)
	for _, a := range n.attrs {
		switch a.Name.Local {
		case "id":
			out = append(out, w.css["#"+a.Value]...)
		case "class":
			for c := range strings.FieldsSeq(a.Value) {
				out = append(out, w.css["."+c]...)
			}
		case "style":
			css, err := stripComments(a.Value)
			if err != nil {
				return nil, err
			}
			for d := range strings.SplitSeq(css, ";") {
				if name, value, ok := strings.Cut(d, ":"); ok {
					out = append(out, w.declare(name, value))
				}
			}
		default:
			out = append(out, a)
		}
	}
	for _, a := range out {
		if strings.HasPrefix(a.Name.Local, "animation") || strings.HasPrefix(a.Name.Local, "-webkit-animation") {
			out = append(out, w.frames...)
			break
		}
	}
	out = append(out, n.extra...)
	for _, a := range out {
		w.checks += 1 + len(a.Value)/20
	}
	if w.checks > maxDeclChecks {
		return nil, InputError("SVGの<style>が複雑すぎます。同じ要素に効く指定を減らしてください")
	}
	return out, nil
}

// weigh は、要素とその中身を描く量を求める。
func (w *svgWeigher) weigh(n *svgNode) (*svgDrawing, error) {
	if n.drawing != nil {
		if !n.drawing.ready {
			return nil, InputError("SVGの中の参照が輪になっています")
		}
		return n.drawing, nil
	}
	d := &svgDrawing{}
	n.drawing = d
	defer func() { d.ready = true }()
	if n.name == "" { // 文字は1つずつ形を描く
		text := strings.TrimSpace(n.text)
		size := min(w.font/w.side, 1)
		var chars, weight float64
		for _, r := range text {
			chars++
			weight += runeCost(r)
		}
		d.add(costShape, chars*.05+weight*size*size, chars*.05+weight)
		d.box = svgBox{sized: chars == 0, placed: chars == 0, x0: math.Inf(1), y0: math.Inf(1), x1: math.Inf(-1), y1: math.Inf(-1)}
		d.text = chars > 0
		return d, nil
	}
	d.box = svgBox{sized: true, placed: true, x0: math.Inf(1), y0: math.Inf(1), x1: math.Inf(-1), y1: math.Inf(-1)}
	d.add(costShape, .1, .1)
	if n.name == "style" || n.name == "title" || n.name == "desc" {
		return d, nil
	}
	if isSVGAnimation(n.name) { // 1コマごとに値を求める
		d.add(costShape, 1, 1)
	}
	for _, c := range n.children {
		x, err := w.weigh(c)
		if err != nil {
			return nil, err
		}
		d.include(x)
	}
	d.defs = d.defs || svgReferred[n.name]
	decls, err := w.declarations(n)
	if err != nil {
		return nil, err
	}

	type ref struct {
		attr string
		node *svgNode
	}
	var refs []ref
	var dashes []string
	size := map[string]float64{} // 図形の大きさ
	at := map[string]float64{}   // 図形の位置
	var length, pathLength float64
	octaves, layers := 1.0, 0.0
	moved := false    // 位置が変わる
	enlarged := false // 拡大されて、中身の大きさをそのまま信じられない
	spill := 0.0      // フィルターの関数で、外へ広がる幅
	var funcs float64
	var shape svgBox
	stroke := func(points, l float64, b svgBox) { // 線を1本加える
		length += l
		shape.include(b, !shape.sized)
		if svgShapes[n.name] {
			d.points += points
			d.add(costPoints, w.lineCost(points, l/w.side, l, b), w.lineCost(points, points, l, b))
		}
	}
	for _, a := range decls {
		name, value := a.Name.Local, a.Value
		switch name {
		case "d":
			stroke(w.path(value))
		case "points":
			stroke(measurePoints(value))
		case "cx", "cy", "x", "y":
			if sized[n.name] && len(n.extra) > 0 {
				moved = true
			}
			if sized[n.name] {
				at[name] = w.size(name, value)
				if strings.HasPrefix(strings.TrimSpace(value), "-") {
					at[name] *= -1
				}
			}
		case "r", "rx", "ry", "width", "height", "x1", "y1", "x2", "y2":
			if sized[n.name] {
				size[name] = max(size[name], w.size(name, value))
			}
		case "pathLength":
			pathLength = max(pathLength, w.size(name, value))
		case "numOctaves":
			if f, err := strconv.ParseFloat(strings.TrimSpace(value), 64); err == nil {
				octaves = min(max(octaves, math.Ceil(f)), 1000)
			}
		case "stroke-dasharray":
			dashes = append(dashes, value)
		case "opacity":
			if svgContainers[n.name] {
				layers = max(layers, 1)
			}
		case "filter", "mask", "clip-path", "mix-blend-mode", "isolation":
			if v := strings.ToLower(value); v != "none" && v != "normal" && v != "auto" {
				layers = max(layers, 1)
			}
			// clip-pathには長い図形を、maskにはグラデーションをいくつも、直接書ける。
			inline := float64(len(value)) / 12
			if len(value) < 100 {
				inline = 0
			}
			d.add(costPoints, inline, inline)
			if name == "mask" {
				layers = max(layers, 2*float64(strings.Count(value, "(")))
			}
			if name == "filter" {
				funcs += float64(len(cssFunc.FindAllString(value, -1)) * cssFuncCost)
				for _, s := range anyNumber.FindAllString(value, -1) {
					f, _ := strconv.ParseFloat(s, 64)
					spill += 6 * math.Abs(f)
				}
				if cssUnit.MatchString(value) {
					spill = math.Inf(1)
				}
			}
		case "transform", "gradientTransform", "patternTransform":
			moved = true
			enlarged = enlarged || enlarges(strings.ToLower(value))
		case "scale", "zoom", "perspective":
			moved = true
			enlarged = enlarged || strings.TrimSpace(value) != "none"
		case "translate", "rotate":
			moved = true
		case "viewBox": // 印の中身は、もともと全面の大きさとみなす
			enlarged = enlarged || n.name != "marker"
		case "maskContentUnits", "clipPathUnits", "patternContentUnits", "primitiveUnits":
			enlarged = enlarged || strings.TrimSpace(value) != "userSpaceOnUse"
		case "animation", "animation-name":
			d.add(costShape, 1, 1)
		case "href":
			if x := w.find(strings.TrimSpace(value)); x != nil && !isSVGAnimation(n.name) {
				v, err := w.weigh(x)
				if err != nil {
					return nil, err
				}
				d.include(v)
				moved = true
			}
		}
		if strings.Contains(value, "(") && !strings.HasPrefix(name, "--") {
			formula, ids := w.calls(value)
			if formula && !(svgPaints[name] && w.colorVars(value)) {
				if name == "stroke-dasharray" {
					return nil, errDash
				}
				w.doubt("計算式")
			}
			for _, id := range ids {
				if x := w.find(id); x != nil {
					refs = append(refs, ref{name, x})
				}
			}
		}
	}

	if svgShapes[n.name] {
		d.shapes++
		switch n.name {
		case "rect":
			length = 2 * (size["width"] + size["height"])
			shape = svgBox{at["x"], at["y"], at["x"] + size["width"], at["y"] + size["height"], true, true}
		case "circle", "ellipse":
			rx, ry := max(size["r"], size["rx"]), max(size["r"], size["ry"])
			length = 2 * math.Pi * max(rx, ry)
			shape = svgBox{at["cx"] - rx, at["cy"] - ry, at["cx"] + rx, at["cy"] + ry, true, true}
		case "line":
			length = size["x1"] + size["x2"] + size["y1"] + size["y2"]
			shape = svgBox{0, 0, max(size["x1"], size["x2"]), max(size["y1"], size["y2"]), true, false}
		}
		if pathLength > 0 { // 点線は、線の長さをこの値とみなして刻まれる
			length = pathLength
		}
		d.length += length
		d.box.include(shape, false)
		if n.name == "text" || n.name == "tspan" || n.name == "textPath" {
			d.box = svgBox{}
		}
		d.add(costShape, w.area(d.box, 1, 0), 1)
	}
	if moved {
		d.box.placed = false
	}
	for _, s := range dashes {
		length := d.length
		if d.text { // 文字の輪郭の長さは分からない
			length = max(length, 1)
		}
		count, err := dashCount(s, length)
		if err != nil {
			return nil, err
		}
		if count > 0 && d.text {
			w.doubt("文字の点線")
		}
		if count > 0 && d.defs { // 印や模様の中身にも受け継がれ、その数だけ描かれる
			w.doubt("印や模様の外側に書いた点線")
			count *= max(w.points, 1)
		}
		d.add(costDash, count/10, count/10)
	}
	area := max(w.area(d.box, 1, 0), minArea)
	d.add(costLayer, layers*layerCost*area, layers*layerCost)
	filters := 0.0
	if funcs > 0 {
		filters++
		d.add(costFilter, funcs*max(w.area(d.box, 1, spill), minArea), funcs)
	}
	primitive := svgPrimitiveCost[n.name] * octaves
	d.add(costFilter, primitive, primitive)
	if n.name == "filter" {
		repeats := w.filterRepeats(n)
		d.add(costFilter, repeats, repeats)
	}
	for _, r := range refs {
		x, err := w.weigh(r.node)
		if err != nil {
			return nil, err
		}
		d.nest = max(d.nest, x.nest)
		times, kind := 1.0, costPaint
		cost, full := x.full.total(), x.full.total()
		switch {
		case r.attr == "marker-start" || r.attr == "marker-end":
			times = max(d.shapes, 1)
		case strings.HasPrefix(r.attr, "marker"):
			times = max(d.points, 1)
		case r.attr == "fill" || r.attr == "stroke":
			cost, full, times = cost+paintCost*area, full+paintCost, max(d.shapes, 1)
		case r.attr == "filter":
			filters++
			cost, kind = x.cost.total()*max(w.area(d.box, r.node.filterGrow(), 0), minArea), costFilter
		case r.attr == "mask" || r.attr == "clip-path":
			cost, kind = x.cost.total(), costLayer
		}
		d.add(kind, cost*times, full*times)
	}
	if filters > 0 { // 入れ子のフィルターは、段数より急に重くなる
		extra := nestCost * (math.Pow(d.nest+filters, 2.4) - math.Pow(max(d.nest, 1), 2.4))
		d.nest += filters
		d.add(costFilter, extra*area, extra)
	}
	if enlarged {
		d.cost = d.full
		d.box = svgBox{}
	}
	return d, nil
}

// runeCost は、文字1つを全面の大きさで描く重さを返す。絵文字は、色の付いた絵として描かれる。
func runeCost(r rune) float64 {
	if r >= 0x1f000 || (r >= 0x2300 && r < 0x2c00 && !(r >= 0x2500 && r < 0x2600)) {
		return 35
	}
	return 1
}

// lineCost は、折れ線1本の重さを返す。spanは、線の長さが絵の一辺の何倍か。
// 塗る手間は長さに比例し、線どうしが何度も交わると、その数だけ増える。
func (w *svgWeigher) lineCost(points, span, length float64, b svgBox) float64 {
	if points == 0 {
		return 0
	}
	// ばらばらに引いた線が交わる数の見込み。曲がりの少ない輪郭や折れ線グラフでは、ほとんど0になる。
	cross := points * points
	if area := (b.x1 - b.x0) * (b.y1 - b.y0); area > 0 {
		cross = min(cross, length*length/(math.Pi*area))
	}
	return points/10 + 1.2*span + cross/4000
}

// filterRepeats は、フィルターの部品が同じ結果を何度も使うとき、描き直しで増える重さを返す。
// ブラウザは途中の結果を使い回さないことがあり、2回ずつ使う部品を並べると、段数だけ倍になる。
func (w *svgWeigher) filterRepeats(n *svgNode) float64 {
	results := map[string]float64{}
	var last, sum float64
	for _, c := range n.children {
		if !strings.HasPrefix(c.name, "fe") || c.drawing == nil {
			continue
		}
		own := c.drawing.cost.total()
		sum += own
		inputs := []*svgNode{c}
		if c.name == "feMerge" {
			inputs = c.children
		}
		total := own
		for _, in := range inputs {
			if in.name == "" {
				continue
			}
			names := map[string]string{"in": ""} // 書かなければ、すぐ前の結果を使う
			for _, a := range in.attrs {
				if a.Name.Local == "in" || a.Name.Local == "in2" {
					names[a.Name.Local] = a.Value
				}
			}
			for _, name := range names {
				x, ok := results[name]
				if !ok && !svgSources[name] {
					x = last
				}
				total += x
			}
		}
		last = min(total, costMost)
		for _, a := range c.attrs {
			if a.Name.Local == "result" {
				results[a.Value] = last
			}
		}
	}
	return max(last-sum, 0)
}

func (d *svgDrawing) include(x *svgDrawing) {
	d.cost.merge(x.cost)
	d.full.merge(x.full)
	d.shapes = min(d.shapes+x.shapes, costMost)
	d.points = min(d.points+x.points, costMost)
	d.length = min(d.length+x.length, 1e30)
	d.text = d.text || x.text
	d.defs = d.defs || x.defs
	d.nest = max(d.nest, x.nest)
	d.box.include(x.box, false)
}

// filterGrow は、<filter>の範囲が元の図形の何倍かを返す。書かなければ1.2倍。
func (n *svgNode) filterGrow() float64 {
	grow := 1.2
	for _, a := range slices.Concat(n.attrs, n.extra) {
		switch a.Name.Local {
		case "filterUnits":
			if a.Value == "userSpaceOnUse" {
				return math.Inf(1)
			}
		case "width", "height":
			f, unit := splitUnit(strings.ToLower(a.Value))
			switch unit {
			case "":
				grow = max(grow, f)
			case "%":
				grow = max(grow, f/100)
			default:
				return math.Inf(1)
			}
		}
	}
	return grow
}

// splitUnit は、数字の大きさと、続く単位に分ける。
func splitUnit(s string) (float64, string) {
	s = strings.TrimSpace(s)
	m := s[:numberLen(s)]
	f, _ := strconv.ParseFloat(m, 64)
	return min(math.Abs(f), 1e30), strings.TrimSpace(s[len(m):])
}

// size は、図形の大きさの指定を読む。割合は絵の範囲に対する値とする。
func (w *svgWeigher) size(name, s string) float64 {
	s = strings.ToLower(strings.TrimSpace(s))
	m := s[:numberLen(s)]
	v, err := strconv.ParseFloat(m, 64)
	if err != nil {
		if s != "" && s != "auto" && s != "none" && s != "inherit" {
			w.doubt(name)
		}
		return 0
	}
	v = min(math.Abs(v), 1e30)
	switch s[len(m):] {
	case "", "px":
		return v
	case "%":
		return v / 100 * w.percent
	}
	w.doubt(name + "の単位")
	return v
}

var errDash = InputError("SVGの点線(stroke-dasharray)は、数字かpxで書いてください。%、em、calc()などは、細かさを確かめられないので使えません")

// dashCount は、線を点線に刻んだときの、線とすき間の数を返す。
func dashCount(s string, length float64) (float64, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	switch s {
	case "", "none", "inherit", "initial", "unset", "null":
		return 0, nil
	}
	var sum, n float64
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return strings.ContainsRune(", \t\r\n\f", r) }) {
		v, err := strconv.ParseFloat(strings.TrimSuffix(f, "px"), 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
			return 0, errDash
		}
		if v < 0 { // 負の値があると、点線にならない
			return 0, nil
		}
		sum, n = sum+v, n+1
	}
	if sum <= 0 {
		return 0, nil
	}
	return min(length/sum*n, costMost), nil
}

// measurePoints は、折れ線の点の数と長さを返す。
func measurePoints(s string) (points, length float64, box svgBox) {
	p := pathReader{s: s}
	var x, y float64
	for {
		nx, ok1 := p.number()
		ny, ok2 := p.number()
		if !ok1 || !ok2 {
			return points, length, box
		}
		box.reach(nx, ny)
		if points > 0 {
			length += math.Hypot(nx-x, ny-y)
		}
		x, y = nx, ny
		points++
	}
}

// measurePath は、パスの点の数と、長さの上限の目安を返す。曲線は、制御点を結んだ長さとする。
func measurePath(s string) (points, length float64, box svgBox) {
	p := pathReader{s: s}
	var x, y, sx, sy float64
	var cmd byte
	line := func(nx, ny float64) {
		length += math.Hypot(nx-x, ny-y)
		x, y = nx, ny
		box.reach(x, y)
		points++
	}
	for {
		c, ok := p.command()
		if ok {
			cmd = c
		} else if p.done() || cmd == 0 || cmd == 'Z' || cmd == 'z' {
			return points, length, box // 読めないところから先は、ブラウザも描かない
		}
		var ox, oy float64
		if cmd >= 'a' {
			ox, oy = x, y
		}
		pairs := 1
		switch cmd {
		case 'Z', 'z':
			line(sx, sy)
			continue
		case 'H', 'h', 'V', 'v':
			v, ok := p.number()
			if !ok {
				return points, length, box
			}
			if cmd == 'H' || cmd == 'h' {
				line(ox+v, y)
			} else {
				line(x, oy+v)
			}
			continue
		case 'A', 'a':
			rx, ok1 := p.number()
			ry, ok2 := p.number()
			_, ok3 := p.number()
			large, ok4 := p.flag()
			_, ok5 := p.flag()
			nx, ok6 := p.number()
			ny, ok7 := p.number()
			if !(ok1 && ok2 && ok3 && ok4 && ok5 && ok6 && ok7) {
				return points, length, box
			}
			chord := math.Hypot(ox+nx-x, oy+ny-y)
			arc := chord * math.Pi / 2
			if large {
				arc = 2 * math.Pi * max(math.Abs(rx), math.Abs(ry), chord/2)
			}
			length += arc
			r := max(math.Abs(rx), math.Abs(ry), chord/2) * 2
			box.reach(x-r, y-r)
			box.reach(x+r, y+r)
			x, y = ox+nx, oy+ny
			box.reach(x, y)
			points += 4
			continue
		case 'C', 'c':
			pairs = 3
		case 'S', 's', 'Q', 'q':
			pairs = 2
		case 'M', 'm', 'L', 'l', 'T', 't':
		default:
			return points, length, box
		}
		for range pairs {
			nx, ok1 := p.number()
			ny, ok2 := p.number()
			if !ok1 || !ok2 {
				return points, length, box
			}
			if cmd == 'M' || cmd == 'm' {
				x, y = ox+nx, oy+ny
				sx, sy = x, y
				box.reach(x, y)
				points++
				cmd-- // MはLに、mはlに。続く数字は線になる
			} else {
				line(ox+nx, oy+ny)
			}
		}
	}
}

func (b *svgBox) reach(x, y float64) {
	if !b.sized {
		*b = svgBox{x, y, x, y, true, true}
		return
	}
	b.x0, b.y0, b.x1, b.y1 = min(b.x0, x), min(b.y0, y), max(b.x1, x), max(b.y1, y)
}

type pathReader struct {
	s string
}

func (p *pathReader) skip() {
	p.s = strings.TrimLeft(p.s, ", \t\r\n\f")
}

func (p *pathReader) done() bool {
	p.skip()
	return p.s == ""
}

func (p *pathReader) command() (byte, bool) {
	if p.done() {
		return 0, false
	}
	c := p.s[0]
	if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') {
		p.s = p.s[1:]
		return c, true
	}
	return 0, false
}

func (p *pathReader) number() (float64, bool) {
	p.skip()
	m := p.s[:numberLen(p.s)]
	if m == "" {
		return 0, false
	}
	p.s = p.s[len(m):]
	v, _ := strconv.ParseFloat(m, 64) // 大きすぎる値は無限大になる
	return min(max(v, -1e30), 1e30), true
}

// numberLen は、先頭にある数の長さを返す。なければ0。点の多い線でも速いよう、正規表現を使わない。
func numberLen(s string) int {
	digits := func(i int) int {
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			i++
		}
		return i
	}
	i := 0
	if i < len(s) && (s[i] == '+' || s[i] == '-') {
		i++
	}
	end := digits(i)
	found := end > i
	if end < len(s) && s[end] == '.' {
		if e := digits(end + 1); e > end+1 || found {
			found, end = true, e
		}
	}
	if !found {
		return 0
	}
	if end < len(s) && (s[end] == 'e' || s[end] == 'E') {
		i = end + 1
		if i < len(s) && (s[i] == '+' || s[i] == '-') {
			i++
		}
		if e := digits(i); e > i {
			end = e
		}
	}
	return end
}

func (p *pathReader) flag() (bool, bool) {
	p.skip()
	if p.s == "" || (p.s[0] != '0' && p.s[0] != '1') {
		return false, false
	}
	v := p.s[0] == '1'
	p.s = p.s[1:]
	return v, true
}
