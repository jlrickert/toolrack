package ui_test

import (
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/auth"
	"github.com/jlrickert/toolrack/internal/core"
	"github.com/jlrickert/toolrack/internal/ui"
)

func stylesheet(t *testing.T) string {
	t.Helper()
	css, err := os.ReadFile("static/app.css")
	require.NoError(t, err)
	// Comments mention classes and colors that are not rules.
	return regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(string(css), "")
}

var (
	classAttr     = regexp.MustCompile(`class="([^"]*)"`)
	classSelector = regexp.MustCompile(`\.([a-z][a-z0-9-]*)`)
	ruleHead      = regexp.MustCompile(`(?m)^[^{}@]*\{`)
)

// classesIn returns the class names used in markup, with a template's
// actions removed.
func classesIn(markup string) []string {
	var out []string
	markup = regexp.MustCompile(`\{\{.*?\}\}`).ReplaceAllString(markup, " ")
	for _, m := range classAttr.FindAllStringSubmatch(markup, -1) {
		out = append(out, strings.Fields(m[1])...)
	}
	return out
}

// styled returns the class names the stylesheet has a rule for.
func styled(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, head := range ruleHead.FindAllString(stylesheet(t), -1) {
		for _, m := range classSelector.FindAllStringSubmatch(head, -1) {
			out = append(out, m[1])
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// layoutOnly are the classes of the page that is one narrow column. The
// gallery has the rail, so it cannot show them.
var layoutOnly = []string{"solo", "wide", "lede"}

func TestTemplatesUseOnlyStyledClasses(t *testing.T) {
	known := styled(t)
	files, err := filepath.Glob("templates/*.html")
	require.NoError(t, err)
	require.NotEmpty(t, files)
	for _, file := range files {
		markup, err := os.ReadFile(file) //nolint:gosec // a file of this package
		require.NoError(t, err)
		for _, class := range classesIn(string(markup)) {
			require.Contains(t, known, class, "%s uses a class the stylesheet does not have", file)
		}
	}
}

func TestGalleryShowsEveryComponent(t *testing.T) {
	rec := get(t, ui.Options{Gallery: true, Migrations: current}, ui.GalleryPath)
	require.Equal(t, http.StatusOK, rec.Code)
	shown := classesIn(rec.Body.String())
	for _, class := range styled(t) {
		if slices.Contains(layoutOnly, class) {
			continue
		}
		require.Contains(t, shown, class, "the stylesheet has a class the gallery does not show")
	}
}

func TestGalleryIsForDevelopment(t *testing.T) {
	// Off: there is no such page, and nothing links to it.
	require.Equal(t, http.StatusNotFound, get(t, ui.Options{}, ui.GalleryPath).Code)
	require.NotContains(t, get(t, ui.Options{Migrations: current}, "/admin").Body.String(), ui.GalleryPath)

	// On: for administrators, like everything under /admin.
	on := ui.Options{Gallery: true, Migrations: current}
	require.Contains(t, get(t, on, "/admin").Body.String(), `href="`+ui.GalleryPath+`"`)
	require.Equal(t, http.StatusForbidden, getAs(t, on, &auth.User{ID: 2, Username: "sam"}, ui.GalleryPath).Code)
	require.Equal(t, http.StatusSeeOther, getAs(t, on, nil, ui.GalleryPath).Code)
}

// tokenBlock is a block of tokens: the sizes, or one theme's colors.
var tokenBlock = regexp.MustCompile(`(?s):root(?:\[data-theme="([a-z-]+)"\])? \{(.*?)\}`)

func TestStylesheetUsesTokens(t *testing.T) {
	rest := tokenBlock.ReplaceAllString(stylesheet(t), "")
	// Past the tokens and the themes, a color is a token.
	require.NotRegexp(t, `#[0-9a-fA-F]{3,8}\b`, rest, "a color outside the tokens")
	require.NotRegexp(t, `\brgba?\(|\bhsla?\(`, rest, "a color outside the tokens")
}

var tokenColor = regexp.MustCompile(`--([a-z-]+): light-dark\(#([0-9a-f]{6}), #([0-9a-f]{6})\);`)

// rgb is an sRGB color, each channel from 0 to 255.
type rgb [3]float64

func parseRGB(t *testing.T, hex string) rgb {
	t.Helper()
	var c rgb
	for i := range c {
		n, err := strconv.ParseUint(hex[2*i:2*i+2], 16, 8)
		require.NoError(t, err)
		c[i] = float64(n)
	}
	return c
}

// over is c at the given share over the color under it, as color-mix in
// srgb mixes, and as a tint of c that is part transparent shows.
func (c rgb) over(under rgb, share float64) rgb {
	var out rgb
	for i := range c {
		out[i] = math.Round(share*c[i] + (1-share)*under[i])
	}
	return out
}

// luminance is the relative luminance of an sRGB color, as WCAG defines it.
func (c rgb) luminance() float64 {
	var sum float64
	for i, weight := range []float64{0.2126, 0.7152, 0.0722} {
		v := c[i] / 255
		if v <= 0.03928 {
			v /= 12.92
		} else {
			v = math.Pow((v+0.055)/1.055, 2.4)
		}
		sum += weight * v
	}
	return sum
}

func contrast(a, b rgb) float64 {
	x, y := a.luminance(), b.luminance()
	return (max(x, y) + 0.05) / (min(x, y) + 0.05)
}

// themes returns each theme's colors by token, the default theme under "".
// A color is its light and its dark value.
func themes(t *testing.T) map[string]map[string][2]string {
	t.Helper()
	out := map[string]map[string][2]string{}
	for _, block := range tokenBlock.FindAllStringSubmatch(stylesheet(t), -1) {
		colors := map[string][2]string{}
		for _, m := range tokenColor.FindAllStringSubmatch(block[2], -1) {
			colors[m[1]] = [2]string{m[2], m[3]}
		}
		if len(colors) == 0 {
			continue // the sizes
		}
		require.NotContains(t, out, block[1], "a theme with two blocks")
		out[block[1]] = colors
	}
	return out
}

// Rule: a person can choose exactly the themes the stylesheet has colors
// for, and every theme sets every color, so none shows another's.
func TestEveryThemeHasItsColors(t *testing.T) {
	styled := themes(t)
	var names []string
	for _, theme := range core.Themes() {
		names = append(names, theme.Name)
		require.Contains(t, styled, theme.Name, "a theme the stylesheet has no colors for")
		require.Len(t, styled[theme.Name], len(styled[""]), "the theme %q does not set every color", theme.Name)
	}
	require.Len(t, styled, len(names), "the stylesheet has a theme nobody can choose")
	require.Empty(t, names[0], "the default theme is first")
}

// Rule: in every theme, light and dark, text can be read: 4.5:1 or more on
// the surfaces it is written on. Words are written on all three surfaces;
// a signal color on the page and on a card; a filled button's words on its
// fill. Some backgrounds are mixed from two colors, and text is read on the
// mix too: a toast's close on the high surface; a mode's word on its own
// tint, on the page and on a card; a diff's line and its number on the tint
// of a line added or taken out.
func TestTextColorsHaveContrast(t *testing.T) {
	// A background is a color, or one color mixed over another.
	type background struct {
		color, under string
		share        float64
	}
	plain := func(color string) background { return background{color: color, share: 1} }
	type pair struct {
		fg string
		bg background
	}
	var pairs []pair
	for _, fg := range []string{"ink", "ink-dim", "link", "direct", "draft", "ok", "warn", "err"} {
		pairs = append(pairs, pair{fg, plain("surface")}, pair{fg, plain("surface-raised")})
	}
	pairs = append(pairs,
		pair{"ink", plain("surface-high")}, pair{"ink-dim", plain("surface-high")},
		pair{"action-ink", plain("link")}, pair{"action-ink", plain("err")})
	// .mode: its color at 12% over what it sits on.
	for _, mode := range []string{"direct", "draft"} {
		for _, under := range []string{"surface", "surface-raised"} {
			pairs = append(pairs, pair{mode, background{mode, under, 0.12}})
		}
	}
	// .diff .add and .del: the signal at 14% over a card.
	for _, signal := range []string{"ok", "err"} {
		for _, fg := range []string{"ink", "ink-dim"} {
			pairs = append(pairs, pair{fg, background{signal, "surface-raised", 0.14}})
		}
	}
	for name, tokens := range themes(t) {
		for _, p := range pairs {
			for _, token := range []string{p.fg, p.bg.color, p.bg.under} {
				if token != "" {
					require.Contains(t, tokens, token)
				}
			}
			for scheme, label := range []string{"light", "dark"} {
				fg, bg := parseRGB(t, tokens[p.fg][scheme]), parseRGB(t, tokens[p.bg.color][scheme])
				on := "--" + p.bg.color
				if p.bg.under != "" {
					bg = bg.over(parseRGB(t, tokens[p.bg.under][scheme]), p.bg.share)
					on = fmt.Sprintf("--%s at %.0f%% over --%s", p.bg.color, 100*p.bg.share, p.bg.under)
				}
				ratio := contrast(fg, bg)
				require.GreaterOrEqual(t, ratio, 4.5, fmt.Sprintf("theme %q, %s: --%s on %s is %.2f:1", name, label, p.fg, on, ratio))
			}
		}
	}
}
