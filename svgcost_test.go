package main

import (
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// repeat は、%を番号に置き換えながらn回並べる。
func repeat(n int, s string) string {
	var b strings.Builder
	for i := range n {
		b.WriteString(strings.ReplaceAll(s, "%", fmt.Sprint(i)))
	}
	return b.String()
}

// zigzag は、画面を横切る線がn本つながったパス。
func zigzag(n int, side float64) string {
	r := rand.New(rand.NewPCG(1, 2))
	var b strings.Builder
	b.WriteString("M0 0")
	for range n {
		fmt.Fprintf(&b, "L%.0f %.0f", r.Float64()*side, r.Float64()*side)
	}
	return b.String()
}

// wander は、海岸線のように、少しずつ進む線を描くパス。
func wander(n int, step float64) string {
	r := rand.New(rand.NewPCG(1, 2))
	var b strings.Builder
	x, y := 500.0, 500.0
	b.WriteString("M500 500")
	for range n {
		x = min(max(x+(r.Float64()*2-1)*step, 0), 1000)
		y = min(max(y+(r.Float64()*2-1)*step, 0), 1000)
		fmt.Fprintf(&b, "L%.1f %.1f", x, y)
	}
	return b.String()
}

// flowchart は、影つきの箱を矢印でつないだ図。AIがよく描く形。
func flowchart(n int) string {
	return `<style>:root{--main:#36c;--line:#789} .box{fill:#fff;stroke:var(--main);stroke-width:2} .box:hover{fill:#eef} .label{font:14px sans-serif;text-anchor:middle} @media (prefers-color-scheme: dark){.box{fill:#223}}</style>
		<defs><marker id="arrow" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="6" markerHeight="6" orient="auto-start-reverse"><path d="M0 0L10 5L0 10z" fill="context-stroke"/></marker>
		<filter id="shadow" x="-20%" y="-20%" width="140%" height="140%"><feDropShadow dx="2" dy="3" stdDeviation="3" flood-color="#000" flood-opacity=".25"/></filter></defs>` +
		repeat(n, `<g transform="translate(%,%)"><rect class="box" width="120" height="40" rx="8" filter="url(#shadow)"/><text class="label" x="60" y="25">手順%</text></g><path d="M0 %H90V200" fill="none" stroke="var(--line)" marker-end="url(#arrow)"/>`)
}

const (
	shadowFilter = `<filter id="f"><feGaussianBlur in="SourceAlpha" stdDeviation="4"/><feOffset dx="2" dy="2" result="b"/><feComponentTransfer><feFuncA type="linear" slope="0.4"/></feComponentTransfer><feMerge><feMergeNode in="b"/><feMergeNode in="SourceGraphic"/></feMerge></filter>`
	glowFilter   = `<filter id="f"><feGaussianBlur stdDeviation="3" result="b"/><feMerge><feMergeNode in="b"/><feMergeNode in="SourceGraphic"/></feMerge></filter>`
	paperFilter  = `<filter id="f"><feTurbulence type="fractalNoise" baseFrequency="0.04" numOctaves="5"/><feColorMatrix type="saturate" values="0"/><feBlend in="SourceGraphic" mode="multiply"/></filter>`
	curve        = `<path fill="#abc" stroke="#123" d="M10 10C20 20 40 20 50 10S80 0 90 10L95 50Z"/>`
	ring         = `<circle id="l" cx="500" cy="500" r="400" fill="none" stroke="red" stroke-width="80" `
)

// svgCases は、見積もりの線引きを確かめる絵。外側の<svg>は0 0 1000 1000。
var svgCases = map[string][]struct{ name, body string }{
	"すぐ表示": {
		{"光る星が80個の夜空", glowFilter + repeat(80, `<circle cx="%" cy="5" r="2" filter="url(#f)"/>`)},
		{"影つきのカード200枚", shadowFilter + repeat(200, `<g filter="url(#f)"><rect width="90" height="60"/></g>`)},
		{"64×64のドット絵", repeat(4096, `<rect x="0" y="0" width="16" height="16" fill="#aabbcc"/>`)},
		{"3,500本の地図", repeat(3500, `<path d="M0 0L10 10" stroke="#333"/>`)},
		{"描画ソフトの2,200本の線", repeat(2200, curve)},
		{"説明の長い図", `<style>text{font:14px sans-serif}</style>` + repeat(40, `<text x="9" y="%0" font-size="14">画面の説明を書いた、すこし長めの文です。もう少し続きます。</text>`)},
		{"簡単な絵", `<rect width="1000" height="1000" fill="#def"/><circle cx="500" cy="500" r="200"/><text x="9" y="9">こんにちは</text>`},
		{"光る星が30個の夜空", glowFilter + repeat(30, `<circle cx="%" cy="5" r="2" filter="url(#f)"/>`)},
		{"まとめて光らせた星が300個", glowFilter + `<g filter="url(#f)">` + repeat(300, `<circle cx="%" cy="5" r="2"/>`) + `</g>`},
		{"影付きの部品が15個", shadowFilter + repeat(15, `<g filter="url(#f)"><rect width="9" height="9"/><circle r="4"/></g>`)},
		{"影をstyleに書く", repeat(20, `<g style="filter: drop-shadow(0 2px 3px #000)"><rect width="9" height="9"/></g>`)},
		{"影を<style>に書く", `<style>.card { filter: drop-shadow(0 2px 3px #000); }</style>` + repeat(20, `<g class="card"><rect width="9" height="9"/></g>`)},
		{"紙の質感と400個の図形", paperFilter + `<rect width="1000" height="1000" filter="url(#f)"/>` + repeat(400, curve)},
		{"描画ソフトの800本の線", repeat(800, curve)},
		{"海岸線を1本で5,000点", `<path fill="#9c9" d="` + wander(5000, 20) + `"/>`},
		{"模様で塗った60個の図形", `<pattern id="p" width="9" height="9"><circle r="2"/><circle r="3"/><path d="M0 0L9 9"/></pattern>` + repeat(60, `<rect width="9" height="9" fill="url(#p)"/>`)},
		{"グラデーションをまとめて指定した木", `<linearGradient id="g"><stop offset="0"/><stop offset=".5"/><stop offset="1"/></linearGradient><g fill="url(#g)">` + repeat(300, `<circle r="%"/>`) + `</g>`},
		{"葉を500枚くり返す", `<g id="l"><path d="M0 0L5 5"/><path d="M1 1"/></g>` + repeat(500, `<use href="#l" x="%"/>`)},
		{"矢印の付いた図", `<marker id="m"><path d="M0 0L5 5"/></marker>` + repeat(40, `<path marker-end="url(#m)" d="M0 0L50 50"/>`)},
		{"半透明の雲が50個", repeat(50, `<g opacity=".6"><ellipse rx="9"/><ellipse rx="8"/><ellipse rx="7"/></g>`)},
		{"点線のグラフ", repeat(20, `<line x2="900" y1="%" y2="%" stroke="#ccc" stroke-dasharray="4 4"/>`) + repeat(100, `<rect width="9" height="%0"/>`)},
		{"CSSの点線は、その線だけに効く", `<style>.grid{stroke:#ccc;stroke-dasharray:4,4}</style>` + repeat(10, `<path class="grid" d="M0 0H1000"/>`) + repeat(1000, `<path d="M0 0L900 900"/>`)},
		{"fill-opacityの散布図500点", `<style>.p{fill:#36c;fill-opacity:.6}</style>` + repeat(500, `<g><circle class="p" cx="%" cy="%" r="3"/><text x="%" y="%">点%</text></g>`)},
		{"またたく星が100個", repeat(100, `<circle r="2"><animate attributeName="opacity" values="1;0;1" dur="2s" repeatCount="indefinite"/></circle>`)},
		{"CSSで動く雪", `<style>@keyframes s{to{transform:translateY(9px)}} .a{animation:s 2s infinite;opacity:.8}</style>` + repeat(100, `<circle class="a" r="2"/>`)},
		{"線が描かれていく絵", `<path d="M0 0L900 900" stroke-dasharray="1300" stroke-dashoffset="1300"><animate attributeName="stroke-dashoffset" to="0" dur="2s"/></path>`},
		{"線の長さをそろえた点線", ring + `pathLength="100" stroke-dasharray="1 1"/>`},
		{"描画ソフトのstyle", `<path style="font-size:12px;fill:#fff;stroke:none;-inkscape-stroke:none;font-family:&quot;Noto Sans&quot;" d="M0 0L5 5"/>`},
		{"影つきの箱と矢印のフローチャート", flowchart(60)},
		{"記号を1つ使った5,000マスのヒートマップ", `<symbol id="s" viewBox="0 0 10 10"><circle cx="5" cy="5" r="4"/></symbol><use href="#s" width="20" height="20"/>` + repeat(5000, `<rect x="1" y="2" width="10" height="10" fill="#36c"/>`)},
		{"2万点を400本に分けた地図", repeat(400, `<path fill="#9c9" stroke="#363" d="`+wander(50, 3)+`"/>`)},
		{"折れ線グラフ", `<polyline fill="none" stroke="#c33" stroke-width="2" points="` + strings.NewReplacer("M", "", "L", " ").Replace(wander(300, 40)) + `"/>`},
		{"グラフの描画ソフトの印", `<g id="figure_1"><g id="line_1"><defs><path id="m1" d="M0 3C1 3 2 2 3 0" style="stroke: #1f77b4"/></defs><g clip-path="url(#c1)">` + repeat(200, `<use xlink:href="#m1" x="%" y="%" style="fill: #1f77b4; stroke: #1f77b4"/>`) + `</g></g></g><defs><clipPath id="c1"><rect width="900" height="900"/></clipPath></defs>`},
		{"描画ソフトのグラデーション", `<defs><linearGradient id="a"><stop offset="0" style="stop-color:#f00;stop-opacity:1"/></linearGradient><linearGradient id="b" xlink:href="#a" gradientUnits="userSpaceOnUse" x1="0" x2="9" gradientTransform="matrix(1 0 0 1 2 3)"/></defs>` + repeat(50, `<path style="opacity:1;fill:url(#b);fill-rule:evenodd;stroke-dasharray:none;stroke-width:0.26458332px" d="m 10,20 c 1,2 3,4 5,6 z"/>`)},
		{"月をマスクで欠けさせる", `<mask id="m"><rect width="100%" height="100%" fill="white"/><circle cx="450" cy="400" r="200" fill="black"/></mask><circle cx="500" cy="500" r="200" fill="gold" mask="url(#m)"/>`},
		{"走る車", `<g><animateTransform attributeName="transform" type="translate" values="0 0;300 0;0 0" dur="6s" repeatCount="indefinite"/><rect width="200" height="60" rx="12"/><circle cx="40" cy="60" r="20"/><circle cx="160" cy="60" r="20"/></g>`},
		{"回る歯車", `<style>@keyframes spin{from{transform:rotate(0deg)}to{transform:rotate(360deg)}} .gear{animation:spin 4s linear infinite;transform-origin:center;transform-box:fill-box}</style><path class="gear" d="M10 10H90V90H10Z"/>`},
	},
	"タップして表示": {
		// 名前だけの条件のほかは、照らし合わせるだけで画面が止まることがある
		{":nth-last-child(… of …)", `<style>` + repeat(100, `circle:nth-last-child(2n+1 of g ~ circle){fill:red}`) + `</style><g/>` + repeat(3900, `<circle r="1"/>`)},
		{":has()", `<style>` + repeat(40, `c%,g:has(~g ~g ~g .q%){fill:red}`) + `</style>` + repeat(4900, `<g><g/></g>`)},
		{":has()を1つだけ", `<style>g:has(path){fill:red}</style><g><path d="M0 0L9 9"/></g>`},
		{"兄弟をたどる条件", `<style>circle ~ circle{fill:red}</style>` + repeat(500, `<circle r="1"/>`)},
		{":not()", `<style>circle:not(.a){fill:red}</style><circle r="1"/>`},
		{"属性の条件", `<style>[r="1"]{fill:red}</style><circle r="1"/>`},
		{"深い条件", `<style>g g g g circle{fill:red}</style><circle r="1"/>`},
		{"指定の入れ子", `<style>g{fill:red;circle{fill:blue}}</style><circle r="1"/>`},
		{"@supports", `<style>@supports (fill:red){circle{fill:red}}</style><circle r="1"/>`},
		{"閉じていない<style>", `<style>circle{fill:red</style><circle r="1"/>`},
		{"maskに書いたグラデーション", repeat(100, `<rect width="99" height="99" mask="linear-gradient(#000,#0000)"/>`)},
		{"印の外側に書いた点線", `<g stroke-dasharray="4"><marker id="m"><circle r="30"/></marker></g><path marker-mid="url(#m)" d="M0 0` + strings.Repeat("L1 1", 280) + `"/>`},
		{"親に書いた点線", `<g stroke-dasharray="4"><path d="M0 0L9 9"/></g>`},
		{"大きさを割合で書くマスク", glowFilter + `<mask id="m" maskContentUnits="objectBoundingBox">` + repeat(20, `<rect width="1" height="1" filter="url(#f)"/>`) + `</mask><rect width="900" height="900" mask="url(#m)"/>`},
		{"viewBoxを変える", glowFilter + `<set attributeName="viewBox" to="0 0 1 1"/>` + repeat(20, `<rect width="1" height="1" filter="url(#f)"/>`)},
		{"フィルターの入れ子", glowFilter + strings.Repeat(`<g filter="url(#f)">`, 4) + `<circle r="9"/>` + strings.Repeat(`</g>`, 4)},
		{"useをはさんだフィルターの入れ子", glowFilter + `<g id="a" filter="url(#f)"><circle r="9"/></g><use href="#a" filter="url(#f)"/>`},
		{"clip-pathに書いた図形", `<rect width="900" height="900" clip-path="polygon(0 0, 9px 0, 9px 9px)"/>`},
		{"自分で交わる1万点の線", `<path fill="#abc" stroke="#000" d="` + zigzag(8000, 1000) + `"/>`},
		{"大きな絵文字を100字", `<text font-size="999">` + repeat(100, "😀") + `</text>`},
		{"とても長い文章", `<text font-size="9">` + repeat(3000, "字") + `</text>`},
		{"切り取って広げる", `<rect width="9" height="9"/><svg preserveAspectRatio="xMidYMid slice" viewBox="0 0 1 9"><rect width="1" height="9"/></svg>`},
		{"変数に模様を入れる", `<pattern id="p" width="9" height="9"><circle r="2"/></pattern><style>:root{--c:url(#p)} circle{fill:var(--c)}</style><circle r="9"/>`},
		{"模様の中の模様", `<pattern id="p" width="9" height="9"><rect width="9" height="9" fill="url(#q)"/></pattern><pattern id="q" width="3" height="3"><circle r="1"/></pattern><circle r="9" fill="url(#p)"/>`},
		{"曲線に沿った文字", `<path id="c" d="M0 0L900 900"/><text><textPath href="#c">こんにちは</textPath></text>`},
		{"ゆらぎのフィルター", `<filter id="f"><feTurbulence baseFrequency=".02"/><feDisplacementMap in="SourceGraphic" scale="9"/></filter><rect width="99" height="99" filter="url(#f)"/>`},
		{"動きを次々につなぐ", `<circle r="9"><animate id="a" attributeName="r" to="1" begin="0s;b.end+.001s" dur=".001s"/><animate id="b" attributeName="r" to="2" begin="a.end" dur=".001s"/></circle>`},
		{"知らない属性", `<rect width="9" height="9" foo="1"/>`},
		{"大きな影つきのカード60枚", shadowFilter + repeat(60, `<g filter="url(#f)"><rect width="900" height="600"/></g>`)},
		{"画面いっぱいの文字を4,000字重ねる", `<text font-size="1000" letter-spacing="-1000">` + repeat(4000, "■") + `</text>`},
		{"文字を親のemで大きくする", `<g style="font-size:99em"><text>` + repeat(4000, "■") + `</text></g>`},
		{"全面の四角を4,000枚", repeat(4000, `<rect width="1000" height="1000"/>`)},
		{"拡大した細かい絵", `<g transform="scale(1.5)">` + repeat(3500, `<path d="M0 0L10 10"/>`) + `</g>`},
		{"3,500本の地図に点滅を1つ", repeat(3500, `<path d="M0 0L10 10" stroke="#333"/>`) + `<circle r="5"><animate attributeName="opacity" values="1;0" dur="1s"/></circle>`},
		{"点の多い線1本", `<path fill="none" stroke="#000" stroke-width="9" d="` + zigzag(10000, 1000) + `"/>`},
		{"知らないCSS", `<g style="text-shadow: 0 0 9px red"><text>x</text></g>`},
		{"<style>の知らないCSS", `<style>text{text-shadow:0 0 9px red}</style><text>x</text>`},
		{"計算式", `<style>:root{--r:9px} circle{r:var(--r)}</style><circle/>`},
		{"大きさの単位", `<circle r="1em" stroke-dasharray="4"/>`},
		{"文字の点線", `<text stroke-dasharray="1">こんにちは</text>`},
		{"知らないものを動かす", `<rect><animate attributeName="x-foo" to="1"/></rect>`},
	},
	"断る": {
		{"maskにグラデーションを1万個", repeat(1000, `<rect width="999" height="999" mask="linear-gradient(#000,#0000)"/>`)},
		{"印の点線を1,150回", `<g stroke-dasharray=".5"><marker id="m">` + repeat(8, `<circle r="300"/>`) + `</marker></g><path marker-mid="url(#m)" d="M0 0` + strings.Repeat("L1 1", 1150) + `"/>`},
		{"マスクの中のぼかしを656個", glowFilter + `<mask id="m" maskContentUnits="objectBoundingBox">` + repeat(656, `<rect width="1" height="1" filter="url(#f)"/>`) + `</mask><rect width="900" height="900" mask="url(#m)"/>`},
		{"模様の中のぼかしを656個", glowFilter + `<pattern id="m" width="1" height="1" patternContentUnits="objectBoundingBox">` + repeat(656, `<rect width="1" height="1" filter="url(#f)"/>`) + `</pattern><rect width="900" height="900" fill="url(#m)"/>`},
		{"viewBoxを変えてぼかしを216個", glowFilter + `<set attributeName="viewBox" to="0 0 1 1"/>` + repeat(216, `<rect width="1" height="1" filter="url(#f)"/>`)},
		{"フィルターの入れ子を58段", glowFilter + strings.Repeat(`<g filter="url(#f)">`, 58) + `<rect width="900" height="900"/>` + strings.Repeat(`</g>`, 58)},
		{"clip-pathに3万点の図形", `<rect width="900" height="900" clip-path="path(evenodd,'` + zigzag(30000, 1000) + `')"/>`},
		{"自分で交わる2万点の線", `<path stroke="#000" d="` + zigzag(20000, 1000) + `"/>`},
		{"大きな絵文字を2,816字", `<text font-size="999">` + repeat(2816, "😀") + `</text>`},
		{"同じ結果を2回ずつ使うフィルター", `<filter id="f"><feGaussianBlur stdDeviation="2" result="a"/>` + repeat(20, `<feMerge result="a"><feMergeNode in="a"/><feMergeNode in="a"/></feMerge>`) + `</filter><circle r="99" filter="url(#f)"/>`},
		// クラウドのブラウザで画面が止まったもの
		{"pathLengthと点線をuseで1,424回", ring + `pathLength="900000" stroke-dasharray="1 1"/>` + repeat(1423, `<use href="#l"/>`)},
		{"pathLengthと点線1個", ring + `pathLength="900000" stroke-dasharray="1"/>`},
		{"細かい点線の円4個", repeat(4, ring+`stroke-dasharray=".005"/>`)},
		{"細かい点線の円1個", ring + `stroke-dasharray=".005"/>`},
		{"setで細かい点線に変える", ring + `><set attributeName="stroke-dasharray" to=".005"/></circle>`},
		{"点の多い線をuseで9回", `<path id="l" fill="none" stroke="#000" stroke-width="9" d="` + zigzag(24000, 1000) + `"/>` + repeat(8, `<use href="#l"/>`)},
		// 同じことを別の書き方で
		{"hrefで別の要素から変える", ring + `/><set href="#l" attributeName="stroke-dasharray" to=".005"/>`},
		{"pathLengthを動かす", ring + `stroke-dasharray="1"><animate attributeName="pathLength" values="1;900000"/></circle>`},
		{"親に点線を書く", `<g stroke-dasharray=".01 .01">` + ring + `/></g>`},
		{"useに点線を書く", `<defs>` + ring + `/></defs><use href="#l" style="stroke-dasharray:.005"/>`},
		{"<style>に点線を書く", `<style>g > circle:not(.x) { stroke-dasharray: .005 }</style><g>` + ring + `/></g>`},
		{"@mediaの中に点線を書く", `<style>@media all{circle{stroke-dasharray:.005!important}}</style>` + ring + `/>`},
		{"@keyframesに点線を書く", `<style>@keyframes a{to{stroke-dasharray:.005}} circle{animation:a 1s}</style>` + ring + `/>`},
		{"長い折れ線の点線", `<path d="` + zigzag(20000, 1000) + `" stroke-dasharray="2"/>`},
		{"割合の大きさと内側のviewBox", `<svg viewBox="0 0 9999999 9999999"><circle r="50%" stroke-dasharray="9"/></svg>`},
		{"折れ線の点", `<polyline id="l" points="` + strings.ReplaceAll(zigzag(24000, 1000)[1:], "L", " ") + `"/>` + repeat(8, `<use href="#l"/>`)},
		{"CSSのd", `<style>path{d:path("` + zigzag(24000, 1000) + `")}</style>` + repeat(9, `<path/>`)},
		{"ぼかしを重ねる", `<filter id="f">` + repeat(400, `<feGaussianBlur stdDeviation="50"/>`) + `</filter><rect width="1000" height="1000" filter="url(#f)"/>`},
		{"雑音を細かく", `<filter id="f">` + repeat(3, `<feTurbulence numOctaves="1e3"/>`) + `</filter>`},
		{"雑音を動かして細かく", `<filter id="f"><feTurbulence><animate attributeName="numOctaves" to="1e3"/></feTurbulence></filter>`},
		{"フィルターを使い回す", glowFilter + `<g id="a" filter="url(#f)"><rect width="900" height="900"/></g>` + repeat(300, `<use href="#a"/>`)},
		{"styleのフィルターを使い回す", glowFilter + repeat(300, `<rect width="900" height="900" style="Filter/**/:url(#f)"/>`)},
		{"<style>のフィルターを使い回す", glowFilter + `<style>rect{fil/**/ter:url("#f")}</style>` + repeat(300, `<rect width="900" height="900"/>`)},
		{"%表記の名前で使い回す", strings.ReplaceAll(glowFilter, `"f"`, `"ff"`) + strings.Repeat(`<rect width="900" height="900" filter="url(#%66f)"/>`, 300)},
		{"フィルターの関数", repeat(2, `<rect filter="`+strings.Repeat("blur(9px) ", 200)+`"/>`)},
		{"半透明を重ねる", repeat(2000, `<g opacity=".9"><rect width="900" height="900"/></g>`)},
		{"半透明をCSSでまとめて", `<style>*{opacity:.9}</style>` + repeat(2000, `<g><rect width="900" height="900"/></g>`)},
		{"線の点ごとに重い印", `<marker id="m">` + repeat(50, `<path d="M0 0"/>`) + `</marker><path marker-mid="url(#m)" d="` + strings.Repeat("L1 1", 500) + `"/><path marker-mid="url(#m)" d="M0 0` + strings.Repeat("L1 1", 500) + `"/>`},
		{"親に書いた印", `<marker id="m">` + repeat(50, `<path d="M0 0"/>`) + `</marker><g marker="url(#m)">` + repeat(100, `<path d="M0 0L1 1L2 2L3 3"/>`) + `</g>`},
		{"重い模様を中身の全部に", `<pattern id="p">` + repeat(100, `<rect/>`) + `</pattern><g fill="url(#p)">` + repeat(200, `<rect/>`) + `</g>`},
		{"重い模様をuseの中身に", `<pattern id="p">` + repeat(100, `<rect/>`) + `</pattern><g id="a">` + repeat(200, `<rect/>`) + `</g><use fill="url(#p)" href="#a"/>`},
		{"小さく書いて拡大した四角", `<g id="a" transform="scale(1000)">` + repeat(100, `<rect width="1" height="1"/>`) + `</g>` + repeat(200, `<use href="#a"/>`)},
		{"CSSで拡大した四角", `<style>.b:hover,.a{transform:scale(1000)}</style><g id="a" class="a">` + repeat(100, `<rect width="1" height="1"/>`) + `</g>` + repeat(200, `<use href="#a"/>`)},
		{"動きで拡大した四角", `<g id="a"><animateTransform attributeName="transform" type="scale" to="1000"/>` + repeat(100, `<rect width="1" height="1"/>`) + `</g>` + repeat(100, `<use href="#a"/>`)},
		{"内側のviewBoxで拡大した四角", `<symbol id="a" viewBox="0 0 1 1">` + repeat(100, `<rect width="1" height="1"/>`) + `</symbol>` + repeat(200, `<use href="#a"/>`)},
		{"小さい点に太い線", `<g id="a" stroke-width="9999">` + repeat(100, `<path d="M0 0h1"/>`) + `</g>` + repeat(200, `<use href="#a"/>`)},
		{"大きさを動かした四角", `<g id="a">` + repeat(100, `<rect width="1" height="1"><set attributeName="width" to="1000"/><set attributeName="height" to="1000"/></rect>`) + `</g>` + repeat(100, `<use href="#a"/>`)},
		{"範囲を広げたフィルター", strings.Replace(glowFilter, "<filter ", `<filter x="-9999%" width="99999%" height="99999%" `, 1) + repeat(300, `<circle r="2" filter="url(#f)"/>`)},
		{"全面の四角を大量に", `<g id="a">` + repeat(100, `<rect width="1000" height="1000"/>`) + `</g>` + repeat(200, `<use href="#a"/>`)},
		{"動く絵のフィルター", glowFilter + repeat(150, `<circle r="500" filter="url(#f)"/>`) + `<circle><animate attributeName="r" to="9"/></circle>`},
		{"CSSで動く絵のフィルター", glowFilter + repeat(150, `<circle r="500" filter="url(#f)"/>`) + `<style>@KEYFRAMES a{to{r:9px}}</style>`},
	},
}

func svgCase(body string) string { return `<svg viewBox="0 0 1000 1000">` + body + `</svg>` }

func TestSVGCost(t *testing.T) {
	out := os.Getenv("SVG_OUT") // 実際に描いて時間を測るときの書き出し先
	for want, cases := range svgCases {
		for i, c := range cases {
			start := time.Now()
			b, info, err := cleanSVG(svgCase(c.body))
			took := time.Since(start)
			got, why := "すぐ表示", ""
			if err != nil {
				got, why = "断る", err.Error()
			} else if info.heavy != "" {
				got, why = "タップして表示", info.heavy
			}
			if got != want || (err != nil && !strings.Contains(why, "重すぎて")) {
				t.Errorf("%s: %sはずが%s: %s", c.name, want, got, why)
			}
			if took > 2*time.Second {
				t.Errorf("%s: 確かめるのに%v", c.name, took)
			}
			t.Logf("%s %s %s", want, c.name, why)
			if out != "" && err == nil {
				os.WriteFile(filepath.Join(out, fmt.Sprintf("%s_%02d_%s.svg", want, i, strings.ReplaceAll(c.name, "/", ""))), b, 0o644)
			}
		}
	}
}

func TestSVGStyleComments(t *testing.T) {
	for in, want := range map[string]string{
		"a/* x */b":                  "ab",
		`a{b:"c"}/* " */d`:           `a{b:"c"}d`,
		`fill:url(#a) /* ( */;x:y`:   `fill:url(#a) ;x:y`,
		`fill:url("#a") /* x */;x:y`: `fill:url("#a") ;x:y`,
		"a /* 終わらない":                 "a ",
		"fill:url(":                  "fill:url(",
		`"`:                          `"`,
		"/**/":                       "",
		"/*/ a */b":                  "b",
	} {
		if got, err := stripComments(in); err != nil || got != want {
			t.Errorf("%q: %q %v、%q のはず", in, got, err, want)
		}
	}
	// コメントに見えて、ブラウザではコメントにならないもの。中の指定を見落とさない。
	for _, css := range []string{`fill:url(#a/*);stroke-dasharray:.005;x:url(*/b)`, `x:"/*";stroke-dasharray:.005;y:"*/"`, `x:url("a)/*b");stroke-dasharray:.005;y:"*/"`} {
		for _, body := range []string{`<style>circle{` + css + `}</style>` + ring + `/>`, ring + `style='` + css + `'/>`} {
			if _, _, err := cleanSVG(svgCase(body)); err == nil {
				t.Errorf("%s: 断るはず", body)
			}
		}
	}
}

// 確かめるサーバーの側が、小さなSVGで長く止まらない。
func TestSVGCostIsQuick(t *testing.T) {
	for name, body := range map[string]string{
		"効く指定が多い":      `<style>` + repeat(2000, `*{x:1}`) + `</style>` + repeat(20000, `<g/>`),
		"同じclass":      `<style>` + repeat(1900, `.a{x:1}`) + `</style>` + repeat(15000, `<g class="a"/>`),
		"指定が多すぎる":      `<style>` + repeat(9000, `.a%{x:1}`) + `</style>`,
		"かっこの入れ子":      `<style>a` + strings.Repeat("(", 50000) + strings.Repeat(")", 50000) + `{x:1}</style>`,
		"数字の並び":        `<path d="M` + strings.Repeat("1", 250000) + `"/>`,
		"短い命令":         `<path d="M0 0` + strings.Repeat("h1v1", 60000) + `"/>`,
		"長いdが多くの要素に効く": `<style>path{d:path("` + strings.Repeat("h1v1", 40000) + `")}</style>` + repeat(15000, `<path/>`),
		"長い値が多くの要素に効く": `<style>g{fill:` + strings.Repeat("blur(1) ", 18000) + `}</style>` + repeat(30000, `<g/>`),
		"参照の多い値":       `<rect fill="` + strings.Repeat("url(#a) ", 30000) + `"/>`,
	} {
		start := time.Now()
		_, _, err := cleanSVG(svgCase(body))
		if d := time.Since(start); d > 2*time.Second {
			t.Errorf("%s: %v かかった(%.80v)", name, d, err)
		}
	}
}

func TestMeasurePath(t *testing.T) {
	for in, want := range map[string][2]float64{
		"M0 0L3 4":             {2, 5},
		"m1,1 3,4-3-4z":        {4, 10},
		"M0 0H10V10h-10v-10":   {5, 40},
		"M0 0C0 10 10 10 10 0": {4, 30},
		"M0 0q5 5 10 0t10 0":   {4, 14.142 + 10},
		"M0 0A5 5 0 0 1 10 0":  {5, 15.708},
		"M0 0a5 5 0 1110 0 0":  {5, 31.416},
		"M0 0a5 5 0 01.5.5":    {5, 1.1107},
		"M.5.5L1.5.5-1.5e0.5":  {3, 4},
		"M0 0L3 4 x L100 100":  {2, 5},
		"M0 0L3":               {1, 0},
		"":                     {0, 0},
		"L1 1":                 {1, 1.4142},
	} {
		if p, l, _ := measurePath(in); p != want[0] || math.Abs(l-want[1]) > .01 {
			t.Errorf("%q: %v点 長さ%.3f、%v のはず", in, p, l, want)
		}
	}
	if p, l, _ := measurePoints("0,0 3,4 3 14"); p != 3 || l != 15 {
		t.Errorf("折れ線: %v %v", p, l)
	}
}

func TestSVGDashErrors(t *testing.T) {
	for _, v := range []string{"0.0005%", "1em", "calc(1px)", "var(--a)", "1px 2vw", "x"} {
		for _, body := range []string{ring + `stroke-dasharray="` + v + `"/>`, ring + `style="stroke-dasharray:` + v + `"/>`, `<style>circle{stroke-dasharray:` + v + `}</style>` + ring + `/>`, ring + `><set attributeName="stroke-dasharray" to="` + v + `"/></circle>`} {
			if _, _, err := cleanSVG(svgCase(body)); err == nil || !strings.Contains(err.Error(), "点線") {
				t.Errorf("%s: 断るはず: %v", body, err)
			}
		}
	}
	for _, v := range []string{"none", "0", "4 4", "4,4px", "", "inherit"} {
		if _, info, err := cleanSVG(svgCase(ring + `stroke-dasharray="` + v + `"/>`)); err != nil || info.heavy != "" {
			t.Errorf("%q: 受け取るはず: %+v %v", v, info, err)
		}
	}
}

// どんな入力でも、落ちず、長く止まらず、書き直したものは同じ判定になる。
func FuzzCleanSVG(f *testing.F) {
	for _, cases := range svgCases {
		for _, c := range cases {
			if len(c.body) < 2000 {
				f.Add(svgCase(c.body))
			}
		}
	}
	f.Fuzz(func(t *testing.T, s string) {
		start := time.Now()
		out, info, err := cleanSVG(s)
		if d := time.Since(start); d > 2*time.Second {
			t.Errorf("%v かかった", d)
		}
		if err != nil {
			return
		}
		if len(out) > maxSVGLen {
			return
		}
		if _, again, err := cleanSVG(string(out)); err != nil || (again.heavy == "") != (info.heavy == "") {
			t.Errorf("書き直すと判定が変わる: %+v %+v %v", info, again, err)
		}
	})
}
