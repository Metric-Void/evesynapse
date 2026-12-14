// Package htmlsanitize makes text written by other players safe to show
// inside a page: mail, pilot bios and corporation descriptions. The
// output is always well-formed on its own, so it can never close the
// page's own containers.
package htmlsanitize

import (
	"html"
	"html/template"
	"net/url"
	"slices"
	"strings"
)

// MailAllowedTags survive sanitizing (attributes stripped; <a>
// keeps a validated href only, <font> a validated color only).
var MailAllowedTags = map[string]bool{
	"a": true, "b": true, "strong": true, "i": true, "em": true,
	"u": true, "s": true, "strike": true, "sub": true, "sup": true,
	"p": true, "br": true, "hr": true, "div": true, "span": true,
	"font": true, "ul": true, "ol": true, "li": true,
	"blockquote": true, "pre": true,
	"h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true,
	"table": true, "thead": true, "tbody": true, "tfoot": true,
	"tr": true, "td": true, "th": true, "caption": true,
}

// MailDropWithContents tags vanish together with everything up to
// their matching close tag (active or embedding content,
// including images, which are also external beacons).
var MailDropWithContents = map[string]bool{
	"script": true, "style": true, "iframe": true, "object": true,
	"embed": true, "form": true, "textarea": true, "select": true,
	"button": true, "title": true, "head": true, "frameset": true,
	"frame": true, "applet": true, "svg": true, "math": true,
	"video": true, "audio": true, "canvas": true, "noscript": true,
	"template": true, "img": true, "input": true, "link": true,
	"meta": true, "base": true, "source": true, "track": true,
}

// MailVoidTags are the allowed tags that never have contents or a
// close tag.
var MailVoidTags = map[string]bool{"br": true, "hr": true}

// MailMaxDepth caps how deeply the output nests. Real mail and
// bios never come close; a body built to nest thousands deep is
// flattened past this point instead of being passed to the browser.
const MailMaxDepth = 64

// Sanitize reduces a raw mail body to safe display HTML.
// It also serves the other player- and CCP-written HTML the app
// shows: pilot bios, corporation descriptions, item descriptions.
//
// The output is always well-formed on its own. Every tag written is
// closed again, by its own close tag, by the close of an element
// around it, or at the end, and a close tag with nothing open to
// match is dropped. A hostile body therefore cannot close the
// page's own containers and draw outside the box it is shown in.
func Sanitize(raw string) template.HTML { return SanitizeLinked(raw, nil) }

// SanitizeLinked is Sanitize with in-app links: an <a> whose href is
// not a usable web link (EVE's showinfo:, killReport:, fitting:) is
// offered to inApp, which may answer with a same-site path (the
// system, pilot, item or kill page the game link names). Only a path
// that starts with one slash is written, so a mapping can never point
// the reader off the site; anything else leaves the link text bare,
// exactly as Sanitize does.
func SanitizeLinked(raw string, inApp func(href string) (string, bool)) template.HTML {
	var out strings.Builder

	// open is the stack of elements currently open in the output.
	// An entry that was not written (an <a> whose href was unusable,
	// or anything nested past MailMaxDepth) still takes its place,
	// so that its close tag is swallowed with it.
	// An entry's name is the tag as the source writes it; element
	// is the tag written in its place (EVE's <color> is written as
	// <font>), so the source's own close tag still finds it.
	type openTag struct {
		name    string
		element string
		written bool
	}
	var open []openTag
	openElementAs := func(name, element, markup string, write bool) {
		if len(open) >= MailMaxDepth {
			return
		}
		if write {
			out.WriteString(markup)
		}
		open = append(open, openTag{name: name, element: element, written: write})
	}
	openTagAs := func(name, markup string, write bool) { openElementAs(name, name, markup, write) }
	closeDownTo := func(depth int) {
		for len(open) > depth {
			top := open[len(open)-1]
			open = open[:len(open)-1]
			if top.written {
				out.WriteString("</" + top.element + ">")
			}
		}
	}
	// closeTag closes the nearest open element of that name, and
	// with it anything left open inside it. No such element: the
	// close tag is a stray and is dropped.
	closeTag := func(name string) {
		for depth, o := range slices.Backward(open) {
			if o.name == name {
				closeDownTo(depth)
				return
			}
		}
	}
	finish := func() template.HTML {
		closeDownTo(0)
		return template.HTML(out.String())
	}

	lastGT := strings.LastIndexByte(raw, '>')
	i := 0
	for i < len(raw) {
		lt := strings.IndexByte(raw[i:], '<')
		if lt < 0 {
			WriteMailText(&out, raw[i:])
			break
		}
		WriteMailText(&out, raw[i:i+lt])
		i += lt

		rest := raw[i:]
		switch {
		case strings.HasPrefix(rest, "<!--"):
			// Comments are dropped whole; an unterminated
			// comment swallows the rest.
			end := strings.Index(rest[4:], "-->")
			if end < 0 {
				return finish()
			}
			i += 4 + end + 3
			continue
		case strings.HasPrefix(rest, "<!"), strings.HasPrefix(rest, "<?"):
			// Doctypes / processing instructions: skip to '>'.
			end := strings.IndexByte(rest, '>')
			if end < 0 {
				return finish()
			}
			i += end + 1
			continue
		}

		// A tag: optional '/', then a name. Anything else makes
		// the '<' literal text.
		j := i + 1
		closing := false
		if j < len(raw) && raw[j] == '/' {
			closing = true
			j++
		}
		start := j
		for j < len(raw) && IsMailTagNameChar(raw[j]) {
			j++
		}
		if j == start {
			WriteMailText(&out, "<")
			i++
			continue
		}
		name := strings.ToLower(raw[start:j])

		end := -1
		if j <= lastGT {
			end = ScanMailTagEnd(raw, j)
		}
		if end < 0 {
			// Unterminated tag: the '<' is literal text.
			WriteMailText(&out, "<")
			i++
			continue
		}
		attrs := raw[j:end]
		selfClosing := strings.HasSuffix(strings.TrimSpace(attrs), "/")
		i = end + 1

		if closing {
			if (MailAllowedTags[name] && !MailVoidTags[name]) || name == "color" {
				closeTag(name)
			}
			continue
		}
		if name == "color" {
			// EVE's own colour tag, as the game writes it into
			// titles and bios: <color=0xAARRGGBB>. It is written
			// as <font> with the colour checked like any other.
			if c, ok := FontColor(eveColorValue(attrs)); ok {
				openElementAs("color", "font", `<font color="`+c+`">`, true)
			} else {
				openElementAs("color", "font", "", false)
			}
			continue
		}
		if MailDropWithContents[name] {
			if selfClosing || name == "img" || name == "input" || name == "link" || name == "meta" || name == "base" || name == "source" || name == "track" || name == "frame" || name == "embed" {
				continue // void droppers have no contents to skip
			}
			closeIdx := IndexMailCloseTag(raw, i, name)
			if closeIdx < 0 {
				return finish() // rest is swallowed content
			}
			gt := strings.IndexByte(raw[closeIdx:], '>')
			if gt < 0 {
				return finish()
			}
			i = closeIdx + gt + 1
			continue
		}
		if !MailAllowedTags[name] {
			continue // unknown tag: drop the tag, keep its text
		}
		switch {
		case MailVoidTags[name]:
			out.WriteString("<" + name + ">")
		case name == "a":
			// An unusable href leaves the link text bare; the
			// unwritten entry swallows its close tag too.
			if href, ok := MailHref(attrs); ok {
				openTagAs("a", `<a href="`+html.EscapeString(href)+`" rel="nofollow noopener noreferrer" target="_blank">`, true)
				break
			}
			path, ok := "", false
			if inApp != nil {
				path, ok = inApp(mailHrefValue(attrs))
				ok = ok && strings.HasPrefix(path, "/") && !strings.HasPrefix(path, "//") && !strings.ContainsAny(path, "\\\n\r\t")
			}
			openTagAs("a", `<a class="mail-in" href="`+html.EscapeString(path)+`">`, ok)
		case name == "font":
			// EVE writes colour into bios and mail with <font>; a
			// colour that parses keeps its colour, nothing else does.
			if c, ok := FontColor(mailAttrValue(attrs, "color")); ok {
				openTagAs("font", `<font color="`+c+`">`, true)
				break
			}
			openTagAs("font", "<font>", true)
		default:
			openTagAs(name, "<"+name+">", true)
		}
	}
	return finish()
}

// eveColorValue reads the value of EVE's <color=...> tag: the text
// after '=', unquoted, with a 0x prefix taken as hex like '#'.
func eveColorValue(attrs string) string {
	v := strings.TrimSpace(attrs)
	v = strings.TrimSpace(strings.TrimSuffix(v, "/"))
	v, ok := strings.CutPrefix(v, "=")
	if !ok {
		return ""
	}
	v = strings.Trim(strings.TrimSpace(v), `"'`)
	if len(v) > 2 && (v[:2] == "0x" || v[:2] == "0X") {
		v = v[2:]
	}
	return v
}

// Title reads a corporation title or character title as ESI returns
// it: EVE escapes decoded, then sanitized like a bio, with EVE's
// colour tags kept and game links pointed at their in-app pages.
func Title(raw string) template.HTML {
	return SanitizeLinked(DecodeEVEEscapes(strings.TrimSpace(raw)), EVELinkPath)
}

// WriteMailText appends a text run: entities decoded, then
// re-escaped, so nothing textual reaches the page as markup.
func WriteMailText(out *strings.Builder, s string) {
	if s == "" {
		return
	}
	out.WriteString(html.EscapeString(html.UnescapeString(s)))
}

// IsMailTagNameChar reports whether c can appear in a tag name.
func IsMailTagNameChar(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

// ScanMailTagEnd finds the '>' ending a tag starting search at
// from, skipping over quoted attribute values.
func ScanMailTagEnd(s string, from int) int {
	var quote byte
	for i := from; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '"', '\'':
			quote = c
		case '<':
			return -1
		case '>':
			return i
		}
	}
	return -1
}

func asciiLowerByte(b byte) byte {
	if b >= 'A' && b <= 'Z' {
		return b | 0x20
	}
	return b
}

func hasPrefixASCIICase(s, prefix string) bool {
	if len(s) < len(prefix) {
		return false
	}
	for i := 0; i < len(prefix); i++ {
		if asciiLowerByte(s[i]) != prefix[i] {
			return false
		}
	}
	return true
}

func isCloseTagBoundary(b byte) bool {
	switch b {
	case '>', ' ', '\t', '\n', '\r', '/':
		return true
	default:
		return false
	}
}

// IndexMailCloseTag locates the close tag for a
// drop-with-contents element, case-insensitively.
func IndexMailCloseTag(s string, from int, name string) int {
	n := len(name)
	need := 2 + n + 1 // "</" + name + boundary
	for i := from; i+need <= len(s); i++ {
		if s[i] != '<' || s[i+1] != '/' {
			continue
		}
		if !hasPrefixASCIICase(s[i+2:], name) {
			continue
		}
		if !isCloseTagBoundary(s[i+2+n]) {
			continue
		}
		return i
	}
	return -1
}

// MailHref extracts and validates the href of an <a> tag's
// attribute text: only absolute http(s) URLs with a host survive
// (EVE's showinfo:/javascript:/relative links do not).
func MailHref(attrs string) (string, bool) {
	value := mailHrefValue(attrs)
	if value == "" {
		return "", false
	}
	u, err := url.Parse(value)
	if err != nil || u.Host == "" {
		return "", false
	}
	if scheme := strings.ToLower(u.Scheme); scheme != "http" && scheme != "https" {
		return "", false
	}
	return value, true
}

// mailHrefValue is an <a> tag's href value, entities decoded and
// trimmed, whatever its scheme; "" when the tag has none.
func mailHrefValue(attrs string) string { return mailAttrValue(attrs, "href") }

// mailAttrValue is one attribute's value from a tag's attribute
// text, entities decoded and trimmed; "" when the tag has none.
func mailAttrValue(attrs, attr string) string {
	n := len(attr)
	for search := 0; search+n <= len(attrs); {
		if !hasPrefixASCIICase(attrs[search:], attr) {
			search++
			continue
		}
		pos := search
		// The name must start an attribute (preceded by space).
		if pos > 0 && attrs[pos-1] != ' ' && attrs[pos-1] != '\t' {
			search = pos + n
			continue
		}
		rest := attrs[pos+n:]
		rest = strings.TrimLeft(rest, " \t")
		if !strings.HasPrefix(rest, "=") {
			search = pos + n
			continue
		}
		rest = strings.TrimLeft(rest[1:], " \t")
		var value string
		if len(rest) > 0 && (rest[0] == '"' || rest[0] == '\'') {
			quote := rest[0]
			if end := strings.IndexByte(rest[1:], quote); end >= 0 {
				value = rest[1 : 1+end]
			}
		} else if end := strings.IndexAny(rest, " \t"); end >= 0 {
			value = rest[:end]
		} else {
			value = rest
		}
		return html.UnescapeString(strings.TrimSpace(value))
	}
	return ""
}
