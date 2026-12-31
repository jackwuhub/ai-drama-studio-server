package wecomnotify

import (
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"strconv"
	"strings"

	"ai-drama-studio-server/internal/opsstats"
)

// The glyph atlas is rasterized from Noto Sans CJK SC at 3x with
// antialiasing. Its SIL OFL notice is distributed alongside the assets.
//
//go:embed assets/chart-glyphs.png assets/chart-glyphs.json
var chartAssets embed.FS

type chartGlyph struct {
	X       int     `json:"x"`
	Y       int     `json:"y"`
	W       int     `json:"w"`
	H       int     `json:"h"`
	DX      int     `json:"dx"`
	DY      int     `json:"dy"`
	Advance float64 `json:"advance"`
}

var glyphAtlas image.Image
var chartFonts map[string]map[string]chartGlyph

func init() {
	pngData, err := chartAssets.ReadFile("assets/chart-glyphs.png")
	if err != nil {
		return
	}
	glyphAtlas, err = png.Decode(bytes.NewReader(pngData))
	if err != nil {
		return
	}
	metadata, err := chartAssets.ReadFile("assets/chart-glyphs.json")
	if err != nil || json.Unmarshal(metadata, &chartFonts) != nil {
		glyphAtlas = nil
	}
}

// chartText draws antialiased glyphs on a baseline.
func chartText(img *image.RGBA, x, y, size int, text string, ink color.Color) {
	if glyphAtlas == nil {
		return
	}
	font := chartFonts[strconv.Itoa(size)]
	pos := float64(x)
	for _, r := range text {
		g, ok := font[string(r)]
		if !ok {
			continue
		}
		if g.W > 0 && g.H > 0 {
			left, top := int(math.Round(pos))+g.DX, y+g.DY
			dst := image.Rect(left, top, left+g.W, top+g.H)
			draw.DrawMask(img, dst, image.NewUniform(ink), image.Point{}, glyphAtlas, image.Pt(g.X, g.Y), draw.Over)
		}
		pos += g.Advance
	}
}

func blendPixel(img *image.RGBA, x, y int, c color.RGBA, alpha float64) {
	if !image.Pt(x, y).In(img.Bounds()) || alpha <= 0 {
		return
	}
	if alpha > 1 {
		alpha = 1
	}
	old := img.RGBAAt(x, y)
	mix := func(a, b uint8) uint8 { return uint8(float64(a)*(1-alpha) + float64(b)*alpha + 0.5) }
	img.SetRGBA(x, y, color.RGBA{mix(old.R, c.R), mix(old.G, c.G), mix(old.B, c.B), 255})
}

// Draw a smooth stroke using distance to the segment at each pixel center.
func chartStroke(img *image.RGBA, x0, y0, x1, y1, r float64, c color.RGBA) {
	dx, dy := x1-x0, y1-y0
	length := dx*dx + dy*dy
	for y := int(math.Floor(math.Min(y0, y1) - r - 1)); y <= int(math.Ceil(math.Max(y0, y1)+r+1)); y++ {
		for x := int(math.Floor(math.Min(x0, x1) - r - 1)); x <= int(math.Ceil(math.Max(x0, x1)+r+1)); x++ {
			t := 0.0
			if length > 0 {
				t = ((float64(x)-x0)*dx + (float64(y)-y0)*dy) / length
				t = math.Max(0, math.Min(1, t))
			}
			dist := math.Hypot(float64(x)-(x0+t*dx), float64(y)-(y0+t*dy))
			blendPixel(img, x, y, c, r+0.5-dist)
		}
	}
}
func chartRect(img *image.RGBA, r image.Rectangle, c color.RGBA) {
	draw.Draw(img, r, image.NewUniform(c), image.Point{}, draw.Src)
}
func niceStep(v float64) float64 {
	if v <= 0 || math.IsInf(v, 0) || math.IsNaN(v) {
		return 1
	}
	p := math.Pow(10, math.Floor(math.Log10(v)))
	for _, n := range []float64{1, 2, 5, 10} {
		if n*p >= v {
			return n * p
		}
	}
	return 10 * p
}

// TrendPNG renders two readable charts from the existing overview snapshot.
// Missing verified profits are left as gaps.
func TrendPNG(days []opsstats.NotificationDay) []byte {
	if len(days) < 2 || glyphAtlas == nil {
		return nil
	}
	if len(days) > 7 {
		days = days[len(days)-7:]
	}
	img := image.NewRGBA(image.Rect(0, 0, 1200, 720))
	bg := color.RGBA{244, 247, 251, 255}
	white := color.RGBA{255, 255, 255, 255}
	ink := color.RGBA{29, 44, 65, 255}
	muted := color.RGBA{93, 109, 130, 255}
	grid := color.RGBA{227, 233, 241, 255}
	colors := []color.RGBA{{13, 133, 104, 255}, {48, 101, 210, 255}}
	chartRect(img, img.Bounds(), bg)
	chartText(img, 34, 46, 30, "AI DRAMA  最近七天运营趋势", ink)
	for panel := 0; panel < 2; panel++ {
		top := 72 + panel*320
		chartRect(img, image.Rect(24, top, 1176, top+302), white)
		label := "已核实利润（元）"
		if panel == 1 {
			label = "模型调用（次）"
		}
		chartText(img, 48, top+39, 30, label, ink)
		values := make([]float64, len(days))
		valid := make([]bool, len(days))
		lo, hi := 0.0, 0.0
		for i, d := range days {
			if panel == 0 {
				if d.Profit == nil {
					continue
				}
				n, err := strconv.ParseFloat(*d.Profit, 64)
				if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
					continue
				}
				values[i] = n
			} else {
				values[i] = float64(d.Calls)
			}
			valid[i] = true
			lo = math.Min(lo, values[i])
			hi = math.Max(hi, values[i])
		}
		step := niceStep((hi - lo) / 4)
		lo = math.Floor(lo/step) * step
		hi = math.Ceil(hi/step) * step
		if hi <= lo {
			hi = lo + step*4
		}
		x0, x1 := 150.0, 1120.0
		y0, y1 := float64(top+66), float64(top+246)
		for v, n := lo, 0; v <= hi+step*0.001 && n < 12; v, n = v+step, n+1 {
			y := y1 - (v-lo)/(hi-lo)*(y1-y0)
			chartRect(img, image.Rect(int(x0), int(y), int(x1), int(y)+1), grid)
			chartText(img, 48, int(y)+6, 18, fmt.Sprintf("%g", v), muted)
		}
		point := func(i int) (float64, float64) {
			return x0 + (x1-x0)*float64(i)/float64(len(days)-1), y1 - (values[i]-lo)/(hi-lo)*(y1-y0)
		}
		for i, d := range days {
			x, _ := point(i)
			if len(d.Date) >= 10 {
				chartText(img, int(x)-25, top+282, 18, strings.TrimPrefix(d.Date[5:], " "), muted)
			}
			if !valid[i] {
				continue
			}
			x, y := point(i)
			if i > 0 && valid[i-1] {
				px, py := point(i - 1)
				chartStroke(img, px, py, x, y, 1.8, colors[panel])
			}
			chartStroke(img, x, y, x, y, 4.2, colors[panel])
		}
	}
	var out bytes.Buffer
	if png.Encode(&out, img) != nil {
		return nil
	}
	return out.Bytes()
}
