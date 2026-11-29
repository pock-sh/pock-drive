package core

import (
	"net/url"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// MaxLinkMessage is how long a link's message may be, as stored (its HTML).
const MaxLinkMessage = 20000

// messageTags are the only elements a link's message keeps: what the editor
// in the share dialog makes (paragraphs, bold, italic, underline, lists,
// headings, quotes, links). Anything else is dropped and its text kept;
// script and style go with their contents.
var messageTags = map[atom.Atom]bool{
	atom.P: true, atom.Br: true, atom.Strong: true, atom.Em: true, atom.U: true, atom.S: true,
	atom.Ul: true, atom.Ol: true, atom.Li: true, atom.H2: true, atom.H3: true, atom.Blockquote: true, atom.A: true,
}

// Others written by browsers' editors, kept as their plain equivalent.
var messageAliases = map[atom.Atom]atom.Atom{
	atom.B: atom.Strong, atom.I: atom.Em, atom.Div: atom.P, atom.Strike: atom.S, atom.Del: atom.S,
	atom.H1: atom.H2, atom.H4: atom.H3, atom.H5: atom.H3, atom.H6: atom.H3,
}

var messageVoid = map[atom.Atom]bool{atom.Br: true}

// messageDropped lose their contents too: none of it is something to read.
var messageDropped = map[atom.Atom]bool{
	atom.Script: true, atom.Style: true, atom.Template: true, atom.Iframe: true, atom.Object: true,
	atom.Embed: true, atom.Noscript: true, atom.Svg: true, atom.Math: true, atom.Head: true, atom.Title: true,
	atom.Textarea: true, atom.Select: true, atom.Button: true,
}

// safeHref keeps a link's address only when it is http(s) or mailto.
func safeHref(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return ""
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https", "mailto":
		return u.String()
	}
	return ""
}

// messageBlocks stand on their own; anything else at the top is gathered
// into paragraphs (a browser's editor leaves its first line bare).
var messageBlocks = map[atom.Atom]bool{
	atom.P: true, atom.Ul: true, atom.Ol: true, atom.Li: true, atom.H2: true, atom.H3: true, atom.Blockquote: true,
}

// messageTag is the tag an element is kept as, and whether it is kept at all.
func messageTag(n *html.Node) (atom.Atom, bool) {
	tag := n.DataAtom
	if alias, ok := messageAliases[tag]; ok {
		tag = alias
	}
	return tag, messageTags[tag]
}

// renderMessage writes one node as kept, and says whether it holds any words.
// Elements with no words in them (an empty paragraph, an empty list item) go.
func renderMessage(n *html.Node, inLink bool) (string, bool) {
	switch n.Type {
	case html.TextNode:
		return html.EscapeString(n.Data), strings.TrimSpace(n.Data) != ""
	case html.ElementNode:
	default:
		return "", false
	}
	if messageDropped[n.DataAtom] {
		return "", false
	}
	tag, keep := messageTag(n)
	href := ""
	if tag == atom.A {
		for _, at := range n.Attr {
			if at.Namespace == "" && strings.EqualFold(at.Key, "href") {
				href = safeHref(at.Val)
			}
		}
		// A link inside a link, or one with no address worth keeping, is its words.
		keep = keep && !inLink && href != ""
	}
	if !keep {
		return renderChildren(n, inLink)
	}
	if messageVoid[tag] {
		return "<" + tag.String() + ">", false
	}
	inner, words := renderChildren(n, inLink || tag == atom.A)
	if !words {
		return "", false
	}
	open := "<" + tag.String()
	if tag == atom.A {
		open += ` href="` + html.EscapeString(href) + `" target="_blank" rel="noopener noreferrer nofollow"`
	}
	return open + ">" + inner + "</" + tag.String() + ">", true
}

func renderChildren(n *html.Node, inLink bool) (string, bool) {
	var b strings.Builder
	words := false
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		s, w := renderMessage(c, inLink)
		b.WriteString(s)
		words = words || w
	}
	return b.String(), words
}

// topLevel lists what stands at the top of the message once wrappers that are
// not kept (a span, a font) are looked through.
func topLevel(nodes []*html.Node, out []*html.Node) []*html.Node {
	for _, n := range nodes {
		if n.Type == html.ElementNode {
			if messageDropped[n.DataAtom] {
				continue
			}
			if _, keep := messageTag(n); !keep {
				var kids []*html.Node
				for c := n.FirstChild; c != nil; c = c.NextSibling {
					kids = append(kids, c)
				}
				out = topLevel(kids, out)
				continue
			}
		}
		out = append(out, n)
	}
	return out
}

// CleanLinkMessage keeps only the formatting a link's message may have and
// drops every attribute but a link's address. Loose lines are put in
// paragraphs and empty ones dropped. A message with no words in it is no
// message (nil), so clearing the editor removes it. The result is safe to put
// into the public page as HTML.
func CleanLinkMessage(in string) (*string, error) {
	if len(in) > MaxLinkMessage {
		return nil, errf(ErrInvalid, "the message is too long; keep it under a page")
	}
	nodes, err := html.ParseFragment(strings.NewReader(in), &html.Node{Type: html.ElementNode, Data: "div", DataAtom: atom.Div})
	if err != nil {
		return nil, errf(ErrInvalid, "the message couldn't be read")
	}
	var b, para strings.Builder
	paraWords, words := false, false
	flush := func() {
		if paraWords {
			b.WriteString("<p>" + strings.TrimSpace(para.String()) + "</p>")
			words = true
		}
		para.Reset()
		paraWords = false
	}
	for _, n := range topLevel(nodes, nil) {
		s, w := renderMessage(n, false)
		if tag, _ := messageTag(n); n.Type == html.ElementNode && messageBlocks[tag] {
			flush()
			b.WriteString(s)
			words = words || w
			continue
		}
		para.WriteString(s)
		paraWords = paraWords || w
	}
	flush()
	if !words {
		return nil, nil
	}
	out := b.String()
	return &out, nil
}
