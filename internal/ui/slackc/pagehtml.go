package slackc

import (
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/net/html"

	"github.com/some-du6e/clack/internal/ui/slackc/css"
)

// HTML to host nodes, for Page. The HTML is untrusted: its size, nodes,
// depth and style text are capped, and elements that run code, embed
// documents, take input or load anything but images are left out.

const (
	pageMaxHTML  = 1 << 20
	pageMaxNodes = 12000
	pageMaxDepth = 80 // deeper content is kept, flattened
	pageMaxCSS   = 256 << 10
	pageMaxImgs  = 200
)

type pageDoc struct {
	nodes []*Node
	body  int64
	ua    string // rules from <body>'s attributes
	sheet string // the <style> elements

	k     int64
	count int
	imgs  int
	css   strings.Builder
	full  bool
}

// dropped elements go with everything in them.
var pageDrop = map[string]bool{
	"script": true, "style": true, "iframe": true, "frame": true, "frameset": true, "object": true, "embed": true,
	"applet": true, "noscript": true, "template": true, "svg": true, "math": true, "video": true, "audio": true,
	"canvas": true, "input": true, "select": true, "textarea": true, "head": true, "title": true, "meta": true,
	"link": true, "base": true, "source": true, "track": true, "param": true, "map": true, "area": true,
}

// unwrapped or renamed: their engine behaviour (submit, label, dialog) is
// for plugins.
var pageRename = map[string]string{"form": "div", "button": "span", "label": "span", "dialog": "div", "picture": "span"}

func parsePage(src string) (*pageDoc, bool) {
	if len(src) > pageMaxHTML {
		return nil, false
	}
	root, err := html.Parse(strings.NewReader(src))
	if err != nil {
		return nil, false
	}
	d := &pageDoc{}
	d.styles(root)
	d.sheet = d.css.String()
	var htmlEl, bodyEl *html.Node
	for c := root.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.ElementNode && c.Data == "html" {
			htmlEl = c
		}
	}
	if htmlEl == nil {
		return nil, false
	}
	for c := htmlEl.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.ElementNode && c.Data == "body" {
			bodyEl = c
		}
	}
	if bodyEl == nil {
		return nil, false // a frameset
	}
	h := d.element(htmlEl, "html", nil)
	b := d.element(bodyEl, "body", h)
	d.body = b.K
	for _, a := range bodyEl.Attr {
		switch a.Key {
		case "text":
			if c := pageColor(a.Val); c != "" {
				d.ua += "body { color: " + c + " }\n"
			}
		case "link":
			if c := pageColor(a.Val); c != "" {
				d.ua += "a { color: " + c + " }\n"
			}
		}
	}
	b.C = d.children(bodyEl, b, 2)
	if d.full || len(b.C) == 0 {
		return nil, false
	}
	indexKids(b.C)
	h.C = []*Node{b}
	indexKids(h.C)
	d.nodes = []*Node{h}
	indexKids(d.nodes)
	return d, true
}

// styles collects every <style> element's text, in document order.
func (d *pageDoc) styles(n *html.Node) {
	stack := []*html.Node{n}
	for len(stack) > 0 {
		n := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if n.Type == html.ElementNode && n.Data == "style" && n.Namespace == "" {
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				if c.Type == html.TextNode && d.css.Len()+len(c.Data) <= pageMaxCSS {
					d.css.WriteString(c.Data)
					d.css.WriteByte('\n')
				}
			}
			continue
		}
		for c := n.LastChild; c != nil; c = c.PrevSibling {
			stack = append(stack, c)
		}
	}
}

// children converts n's children under parent.
func (d *pageDoc) children(n *html.Node, parent *Node, depth int) []*Node {
	var out []*Node
	tabular := false
	switch parent.T {
	case "table", "thead", "tbody", "tfoot", "tr", "colgroup":
		tabular = true
	}
	var walk func(n *html.Node, flat int)
	walk = func(n *html.Node, flat int) {
		for c := n.FirstChild; c != nil && !d.full; c = c.NextSibling {
			switch c.Type {
			case html.TextNode:
				if tabular && strings.TrimSpace(c.Data) == "" {
					continue
				}
				d.node()
				out = append(out, &Node{T: "#", V: c.Data, parent: parent})
			case html.ElementNode:
				tag := c.Data
				if pageDrop[tag] {
					continue
				}
				if r, ok := pageRename[tag]; ok {
					tag = r
				}
				if tabular && c.Data == "form" {
					walk(c, flat)
					continue
				}
				if depth >= pageMaxDepth && flat < 1000 {
					walk(c, flat+1) // its content, without it
					continue
				}
				if depth >= pageMaxDepth {
					continue
				}
				if tag == "img" {
					if d.imgs++; d.imgs > pageMaxImgs {
						continue
					}
				}
				e := d.element(c, tag, parent)
				e.C = d.children(c, e, depth+1)
				indexKids(e.C)
				out = append(out, e)
			}
		}
	}
	walk(n, 0)
	return out
}

func (d *pageDoc) node() {
	if d.count++; d.count > pageMaxNodes {
		d.full = true
	}
}

var (
	pageDim      = regexp.MustCompile(`^\s*(\d{1,5}(?:\.\d+)?)\s*(%|px)?\s*$`)
	pageHex      = regexp.MustCompile(`^[0-9a-fA-F]{6}$`)
	pageColorRe  = regexp.MustCompile(`^(#[0-9a-fA-F]{3,8}|[a-zA-Z]{3,30})$`)
	pageCollapse = regexp.MustCompile(`(?i)border-collapse\s*:\s*collapse`)
	pageSpacing  = regexp.MustCompile(`(?i)border-spacing\s*:\s*(\d{1,3})`)
)

func pageColor(s string) string {
	s = strings.TrimSpace(s)
	if pageHex.MatchString(s) {
		return "#" + s
	}
	if pageColorRe.MatchString(s) {
		return s
	}
	return ""
}

// pageLength is an HTML dimension attribute as a CSS length.
func pageLength(s string) string {
	m := pageDim.FindStringSubmatch(s)
	if m == nil {
		return ""
	}
	if m[2] == "%" {
		return m[1] + "%"
	}
	return m[1] + "px"
}

var pageSides = [4]string{"top", "right", "bottom", "left"}

func (e *Node) hint(prop, val string) {
	if val != "" {
		e.hints = append(e.hints, css.Decl{Prop: prop, Value: val})
	}
}

func (e *Node) hintBox(format, val string) {
	for _, s := range pageSides {
		e.hint(strings.Replace(format, "*", s, 1), val)
	}
}

func (e *Node) propStr(name string) string {
	s, _ := e.P[name].(string)
	return s
}

// tableOf is the <table> a cell or row is in.
func tableOf(e *Node) *Node {
	for p := e.parent; p != nil; p = p.parent {
		if p.T == "table" {
			return p
		}
	}
	return nil
}

// element converts n (without children): its attributes, inline style and
// presentational hints.
func (d *pageDoc) element(n *html.Node, tag string, parent *Node) *Node {
	d.node()
	d.k++
	e := &Node{T: tag, K: d.k, P: Props{}, parent: parent}
	for _, a := range n.Attr {
		if a.Namespace != "" || strings.HasPrefix(a.Key, "on") {
			continue
		}
		switch a.Key {
		case "class":
			e.Class = strings.Fields(a.Val)
		case "id":
			e.ID = a.Val
		case "style":
			e.Style = css.ParseDecls(a.Val)
			e.P["style-text"] = a.Val
		case "hidden":
			e.P[a.Key] = true
		case "href":
			u := strings.TrimSpace(a.Val)
			lu := strings.ToLower(u)
			if tag == "a" && (strings.HasPrefix(lu, "http://") || strings.HasPrefix(lu, "https://") || strings.HasPrefix(lu, "mailto:")) {
				e.P[a.Key] = u
			}
		case "title", "tabindex", "contenteditable", "open", "autofocus", "draggable":
		default:
			e.P[a.Key] = a.Val
		}
	}
	if tag == "a" && e.propStr("href") == "" {
		e.T = "span" // not a link: none of a link's look
	}
	d.hints(e, parent)
	return e
}

func (d *pageDoc) hints(e *Node, parent *Node) {
	if c := pageColor(e.propStr("bgcolor")); c != "" {
		e.hint("background-color", c)
	}
	switch e.T {
	case "table", "td", "th", "tr", "div", "hr", "img", "col":
		w, h := pageLength(e.propStr("width")), pageLength(e.propStr("height"))
		// an image's pixel size is its natural size (layoutReplaced)
		if e.T != "img" || strings.HasSuffix(w, "%") {
			e.hint("width", w)
			if e.T == "img" {
				delete(e.P, "width")
			}
		}
		if e.T != "img" && !strings.HasSuffix(h, "%") {
			e.hint("height", h)
		}
	case "font":
		e.hint("color", pageColor(e.propStr("color")))
		if face := e.propStr("face"); face != "" && !strings.ContainsAny(face, ";{}()") {
			e.hint("font-family", face)
		}
		if s, err := strconv.Atoi(strings.TrimSpace(e.propStr("size"))); err == nil && s >= 1 && s <= 7 {
			e.hint("font-size", []string{"10px", "13px", "16px", "18px", "24px", "32px", "48px"}[s-1])
		}
	}
	align := strings.ToLower(strings.TrimSpace(e.propStr("align")))
	switch align {
	case "left", "right", "center", "justify":
		switch e.T {
		case "table":
			if align == "center" {
				e.hint("margin-left", "auto")
				e.hint("margin-right", "auto")
			} else if align == "right" {
				e.hint("margin-left", "auto")
			}
		case "img":
		default:
			e.hint("text-align", align)
		}
	}
	// <center> and align=center centre the tables in them too
	if e.T == "table" && align == "" && parent != nil &&
		(parent.T == "center" || strings.EqualFold(parent.propStr("align"), "center")) {
		e.hint("margin-left", "auto")
		e.hint("margin-right", "auto")
	}
	// a table inside inline elements (<font>, <a>) is still a block
	if e.T == "table" || e.T == "div" || e.T == "p" {
		for p := parent; p != nil; p = p.parent {
			if uaDisplay(p.T, rNone) != css.DisplayInline {
				break
			}
			if len(p.hints) == 0 || p.hints[len(p.hints)-1].Prop != "display" {
				p.hint("display", "block")
			}
		}
	}
	// a browser starts a table's text at the left again where <center> or an
	// align attribute (not CSS text-align) centred what's around it
	if e.T == "table" {
		for p := parent; p != nil; p = p.parent {
			if strings.Contains(strings.ToLower(p.propStr("style-text")), "text-align") {
				break
			}
			if p.T == "center" || p.propStr("align") != "" && p.T != "table" {
				e.hint("text-align", "left")
				break
			}
		}
	}
	switch e.T {
	case "table":
		text := e.propStr("style-text")
		switch {
		case pageCollapse.MatchString(text):
			e.P["cellspacing"] = "0"
		case pageSpacing.MatchString(text):
			e.P["cellspacing"] = pageSpacing.FindStringSubmatch(text)[1]
		}
		if b := pageLength(e.propStr("border")); b != "" && b != "0px" {
			e.hintBox("border-*-width", b)
			e.hintBox("border-*-style", "solid")
			e.hintBox("border-*-color", "#888888")
		}
	case "td", "th":
		t := tableOf(e)
		pad := "1px"
		if t != nil {
			if p := pageLength(t.propStr("cellpadding")); p != "" {
				pad = p
			}
			if b := pageLength(t.propStr("border")); b != "" && b != "0px" {
				e.hintBox("border-*-width", "1px")
				e.hintBox("border-*-style", "solid")
				e.hintBox("border-*-color", "#888888")
			}
		}
		e.hintBox("padding-*", pad)
		va := strings.ToLower(e.propStr("valign"))
		if va == "" && parent != nil {
			va = strings.ToLower(parent.propStr("valign"))
			if va == "" && parent.parent != nil {
				va = strings.ToLower(parent.parent.propStr("valign"))
			}
		}
		switch va {
		case "top", "middle", "bottom":
			e.hint("vertical-align", va)
		}
		if _, ok := e.P["nowrap"]; ok {
			e.hint("white-space", "nowrap")
		}
	}
}
