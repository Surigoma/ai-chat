package main

import (
	"regexp"
	"strings"
)

// 重い書き方を探して塞いでも、見落としは残る。そこで、押さなくてもすぐ表示するのは、
// ここに並べた書き方だけでできたSVGに限る。並んでいない要素、属性、CSSは、軽そうに
// 見えても「タップして表示」にする。足すときは、重さの見積もり(svgcost.go)が、
// ほかの書き方と組み合わせても合うことを確かめ、svgcost_test.goに例を加える。

var (
	simpleElements = svgSet(`svg g defs title desc symbol use style
		path rect circle ellipse line polyline polygon text tspan
		linearGradient radialGradient stop pattern clipPath mask marker
		animate animateTransform animateMotion set
		filter feGaussianBlur feOffset feDropShadow feFlood feComposite feMerge feMergeNode feBlend
		feColorMatrix feComponentTransfer feFuncA feFuncB feFuncG feFuncR feTurbulence`)

	// simpleAnimated は、すぐ表示する絵で動かしてよい属性。
	simpleAnimated = svgSet(`opacity fill-opacity stroke-opacity stop-opacity fill stroke stop-color
		stroke-width stroke-dashoffset stroke-dasharray offset x y dx dy cx cy r rx ry width height
		x1 y1 x2 y2 points d transform visibility display`)
)

// 値の形。
const (
	reNumber = `[+-]?(?:\d+\.?\d*|\.\d+)(?:e[+-]?\d+)?`
	reLength = reNumber + `(?:px|%)?`
	reColor  = `(?:#[0-9a-f]{3,8}|[a-z]+|context-(?:fill|stroke)|(?:rgb|hsl)a?\([\d\s.,%/+-]*(?:deg)?[\d\s.,%/+-]*\))`
	reID     = `url\(\s*["']?#[^"'()\s]+["']?\s*\)`
)

func whole(pattern string) *regexp.Regexp {
	return regexp.MustCompile(`(?i)^\s*(?:` + pattern + `)\s*$`)
}

// simpleValues は、すぐ表示する絵で使える属性とCSSの指定を、値の形で分けたもの。
var simpleValues = map[string]*regexp.Regexp{}

func init() {
	for _, v := range []struct{ pattern, names string }{
		// 色と塗り
		{reColor + `|` + reID + `|var\(--[\w-]+\s*(?:,\s*` + reColor + `)?\s*\)`,
			`fill stroke color stop-color flood-color background background-color`},
		// 数1つ
		{reLength + `|auto|inherit|none`,
			`opacity fill-opacity stroke-opacity stop-opacity flood-opacity stroke-width stroke-miterlimit stroke-dashoffset
			width height cx cy r rx ry x1 y1 x2 y2 fx fy fr offset refX refY markerWidth markerHeight pathLength textLength
			max-width max-height min-width min-height border-radius numOctaves seed slope intercept amplitude exponent k1 k2 k3 k4 radius`},
		{reNumber + `(?:px|%|em)?|normal|inherit|[a-z-]+`, `letter-spacing word-spacing line-height baseline-shift font-size font-weight`},
		// 数の並び
		{`[\d\s.,e+-]*`, `points viewBox stdDeviation baseFrequency tableValues`},
		{`(?:` + reNumber + `(?:px)?[\s,]*)*|none|inherit`, `stroke-dasharray`},
		{`(?:` + reNumber + `(?:px|%|em)?[\s,]*)*|auto`, `x y dx dy margin padding`},
		{`(?:(?:` + reLength + `|[a-z]+)\s*){0,3}`, `transform-origin`},
		{`[mlhvcsqtaz\d\s.,e+-]*`, `d`},
		{`(?:(?:translate[xy]?|rotate|scale[xy]?|matrix|skew[xy])\s*\((?:` + reNumber + `(?:px|deg|turn|%|em)?[\s,]*)*\)[\s,]*)*|none`,
			`transform gradientTransform patternTransform`},
		// 決まった言葉
		{`[a-z-]+`, `stroke-linecap stroke-linejoin fill-rule clip-rule vector-effect shape-rendering text-rendering
			color-interpolation color-interpolation-filters text-anchor text-align dominant-baseline alignment-baseline
			font-style font-variant font-stretch display visibility overflow white-space direction writing-mode text-decoration
			transform-box pointer-events cursor user-select gradientUnits patternUnits filterUnits maskUnits markerUnits
			spreadMethod lengthAdjust xml:space`},
		{`[a-z\s]+`, `paint-order`},
		{`none|x(?:min|mid|max)y(?:min|mid|max)(?:\s+meet)?`, `preserveAspectRatio`},
		{`userSpaceOnUse`, `patternContentUnits maskContentUnits clipPathUnits primitiveUnits`},
		{`auto|auto-start-reverse|` + reNumber + `(?:deg)?`, `orient`},
		// 文字
		{`[^(){};]*`, `font-family`},
		{`[^(){};]*\d(?:px)?(?:\s*/\s*[\d.]+(?:px)?)?\s[^(){};]*`, `font`},
		// ほかの要素を指すもの。指す先の種類はcomplicatedで確かめる
		{reID + `|none`, `mask clip-path marker marker-start marker-mid marker-end`},
		{reID + `|none|(?:(?:drop-shadow\((?:\s*` + reNumber + `(?:px)?){2,3}\s*` + reColor + `?\s*\)|blur\(\s*` + reNumber + `(?:px)?\s*\)|` +
			`(?:brightness|contrast|saturate|grayscale|sepia|invert|opacity|hue-rotate)\(\s*` + reNumber + `(?:%|deg)?\s*\))\s*){1,3}`, `filter`},
		{`#\S+`, `href`},
		// フィルターの部品
		{`[\w-]+`, `in in2 result type mode operator`},
		// 動き
		{`(?:[+-]?[\d.:]+(?:ms|s|min|h)?[\s;]*)*|indefinite`, `begin dur end min max`}, // ほかの動きの終わりを待つ書き方は、1コマに何度も起こせる
		{`[\w\s.,:;%+-]*`, `repeatCount repeatDur calcMode keyTimes keySplines keyPoints additive accumulate restart attributeType attributeName`},
		{`[\w\s.,:;%#()+-]*`, `values from to by`},
		{`[mlhvcsqtaz\d\s.,e+-]*`, `path`},
		{`(?:[\w\s.,%+-]|(?:cubic-bezier|steps|linear)\([\w\s.,%+-]*\))*`,
			`animation animation-name animation-duration animation-delay animation-direction animation-fill-mode
			animation-iteration-count animation-timing-function animation-play-state`},
		// 絵に響かないもの
		{`[^<>]*`, `lang role tabindex focusable version baseProfile`},
	} {
		re := whole(v.pattern)
		for name := range strings.FieldsSeq(v.names) {
			simpleValues[name] = re
		}
	}
	simpleValues["rotate"] = whole(`(?:` + reNumber + `[\s,]*)*|auto|auto-reverse`) // 文字の向きと、動く向き
}

var (
	simpleColor = whole(reColor)
	cssVar      = whole(`var\((--[\w-]+)\s*(?:,\s*` + reColor + `)?\s*\)`)
	cssVarValue = whole(`[^(){};"']*|` + reColor)

	// 兄弟をたどる「+」「~」、「:has()」「:nth-child()」、属性の条件は、要素が多いと、
	// 照らし合わせるだけで何十秒もかかる。名前だけの条件を、3段までの入れ子で認める。
	reCompound     = `(?:(?:[a-z][\w-]*|\*)(?:[.#][\w-]+){0,3}|(?:[.#][\w-]+){1,3}|:root)(?::hover)?`
	reSelector     = reCompound + `(?:(?:\s*>\s*|\s+)` + reCompound + `){0,2}`
	simpleSelector = whole(reSelector + `(?:\s*,\s*` + reSelector + `)*`)
	simpleMedia    = whole(`@media\s*(?:screen|all|\(\s*(?:prefers-color-scheme|prefers-reduced-motion)\s*:\s*[a-z-]+\s*\))`)
	simpleFrames   = whole(`@(?:-webkit-)?keyframes\s+[\w-]+`)
	simpleStep     = whole(`(?:from|to|[\d.]+%)(?:\s*,\s*(?:from|to|[\d.]+%))*`)
)

type cssPrelude struct {
	text, parent string
	depth        int
}

// noteVar は、CSSの変数を覚える。色のほかの値も入る変数は、色を選ぶのに使っても見積もれない。
func (w *svgWeigher) noteVar(name, value string) {
	name = strings.ToLower(strings.TrimSpace(name))
	if strings.HasPrefix(name, "--") {
		always, seen := w.vars[name]
		w.vars[name] = (always || !seen) && simpleColor.MatchString(value)
	}
}

// colorVars は、値が、いつも色になる変数1つかを返す。
func (w *svgWeigher) colorVars(value string) bool {
	m := cssVar.FindStringSubmatch(value)
	return m != nil && w.vars[strings.ToLower(m[1])]
}

const maxSimpleText = 2_000 // 1つの<text>の文字数

// complicated は、すぐ表示してよいと分かっている書き方のほかのものを1つ返す。なければ空。
func (w *svgWeigher) complicated(root *svgNode) string {
	if w.oddCSS {
		return "<style>の読めない書き方"
	}
	for _, p := range w.preludes {
		ok := false
		switch parent := strings.ToLower(p.parent); {
		case p.depth == 0:
			ok = simpleSelector.MatchString(p.text) || simpleMedia.MatchString(p.text) || simpleFrames.MatchString(p.text)
		case strings.HasPrefix(parent, "@media"):
			ok = simpleSelector.MatchString(p.text)
		case strings.HasPrefix(parent, "@"):
			ok = simpleStep.MatchString(p.text)
		}
		if !ok || p.depth > 1 {
			return "<style>の" + clip(p.text)
		}
	}
	if root.drawing.nest > 1 {
		return "フィルターの入れ子"
	}
	w.checks = 0
	c := simpleCheck{w: w, seen: map[[2]string]bool{}}
	return c.walk(root, nil, "", false)
}

func clip(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 40 {
		return string(r[:40]) + "…"
	}
	return s
}

type simpleCheck struct {
	w    *svgWeigher
	seen map[[2]string]bool // 確かめ終えた指定。同じ値が多くの要素に効くことがある
}

// walk は、要素とその中身を確かめる。insideは外側にある印や模様の要素、carriedは、
// 外側の要素に、中身へ受け継がれる参照(模様の塗りや印)があること。
func (c *simpleCheck) walk(n, parent *svgNode, inside string, carried bool) string {
	if n.name == "" {
		return ""
	}
	tag := "<" + n.name + ">"
	if !simpleElements[n.name] || (n.name == "svg" && parent != nil) {
		return tag
	}
	if svgReferred[n.name] {
		if inside != "" || carried {
			return "ほかの指定の中に書いた" + tag
		}
		inside = n.name
	}
	switch {
	case n.name == "filter":
		if inside != "" {
			return inside + "の中の" + tag
		}
	case strings.HasPrefix(n.name, "fe"):
		if parent.name != "filter" && !strings.HasPrefix(parent.name, "fe") {
			return "<filter>の外の" + tag
		}
	case parent != nil && (parent.name == "filter" || strings.HasPrefix(parent.name, "fe")) && n.name != "title" && n.name != "desc":
		return "<filter>の中の" + tag
	case n.name == "use" && inside != "":
		return "<" + inside + ">の中の" + tag
	case isSVGAnimation(n.name):
		if inside != "" || parent == nil || parent.name == "svg" {
			return "<" + parent.name + ">の中の" + tag
		}
	case n.name == "text":
		if textLength(n) > maxSimpleText {
			return "長い<text>"
		}
	}
	decls, err := c.w.declarations(n)
	if err != nil {
		return "指定の多い<style>"
	}
	for _, a := range decls {
		name, value := a.Name.Local, a.Value
		if isSVGAnimation(n.name) {
			if name == "href" || (name == "attributeName" && !simpleAnimated[strings.TrimSpace(value)]) {
				return "動きの" + name + "=" + clip(value)
			}
		}
		if !c.simple(name, value) {
			return clip(name + ": " + value)
		}
		if name == "stroke-dasharray" && !svgShapes[n.name] && strings.TrimSpace(value) != "none" {
			return tag + "に書いたstroke-dasharray"
		}
		if (name == "stroke-dasharray" || name == "marker" || strings.HasPrefix(name, "marker-")) && inside != "" {
			return "<" + inside + ">の中の" + name
		}
		if inside != "" && strings.Contains(value, "(") && (name == "filter" || name == "mask" || name == "clip-path") {
			return "<" + inside + ">の中の" + name
		}
		if name == "href" && !isSVGAnimation(n.name) {
			x := c.w.find(strings.TrimSpace(value))
			if x == nil {
				return "指す先のないhref"
			}
			gradient := strings.HasSuffix(n.name, "Gradient")
			if ok := svgShapes[x.name] || x.name == "g" || x.name == "symbol" || x.name == "use"; (n.name != "use" || !ok) && (!gradient || !strings.HasSuffix(x.name, "Gradient")) {
				return tag + "のhref"
			}
		}
		if !strings.Contains(value, "(") {
			continue
		}
		_, ids := c.w.calls(value)
		for _, id := range ids {
			x := c.w.find(id)
			if x == nil {
				return "指す先のない" + name
			}
			ok := false
			switch {
			case name == "filter" || name == "mask":
				ok = x.name == name
			case name == "clip-path":
				ok = x.name == "clipPath"
			case strings.HasPrefix(name, "marker"):
				ok = x.name == "marker"
				carried = true
			case name == "fill" || name == "stroke":
				ok = strings.HasSuffix(x.name, "Gradient") || (x.name == "pattern" && inside == "")
				carried = carried || x.name == "pattern"
			}
			if !ok {
				return name + "が指す<" + x.name + ">"
			}
		}
	}
	for _, x := range n.children {
		if what := c.walk(x, n, inside, carried); what != "" {
			return what
		}
	}
	return ""
}

func (c *simpleCheck) simple(name, value string) bool {
	if strings.HasPrefix(name, "data-") || strings.HasPrefix(name, "aria-") || strings.HasPrefix(name, "-inkscape-") {
		return true
	}
	key := [2]string{name, value}
	if ok, found := c.seen[key]; found {
		return ok
	}
	re := simpleValues[name]
	if strings.HasPrefix(name, "--") {
		re = cssVarValue
	}
	ok := re != nil && re.MatchString(value)
	c.seen[key] = ok
	return ok
}

func textLength(n *svgNode) int {
	total := len([]rune(strings.TrimSpace(n.text)))
	for _, c := range n.children {
		total += textLength(c)
	}
	return total
}
