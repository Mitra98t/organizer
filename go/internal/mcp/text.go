package mcp

import (
	"regexp"
	"strings"

	"golang.org/x/net/html"
)

// htmlText is the readable text of an HTML page for a model: what is shown, blocks on lines of their own, headings
// and list items marked as in Markdown, links with their address; scripts, styles and the like left out.
func htmlText(src string) string {
	z := html.NewTokenizer(strings.NewReader(src))
	var b strings.Builder
	skip := 0
	var href string
	nl := func(n int) {
		s := b.String()
		trail := len(s) - len(strings.TrimRight(s, "\n"))
		for i := trail; i < n && b.Len() > 0; i++ {
			b.WriteByte('\n')
		}
	}
	for {
		tt := z.Next()
		switch tt {
		case html.ErrorToken:
			return tidy(b.String())
		case html.TextToken:
			if skip == 0 {
				t := spaceRe.ReplaceAllString(string(z.Text()), " ")
				if strings.HasSuffix(b.String(), "\n") || b.Len() == 0 {
					t = strings.TrimLeft(t, " ")
				}
				b.WriteString(t)
			}
		case html.StartTagToken, html.EndTagToken, html.SelfClosingTagToken:
			name, hasAttr := z.TagName()
			tag := string(name)
			start := tt != html.EndTagToken
			switch tag {
			case "script", "style", "noscript", "template", "svg", "head":
				if tt == html.StartTagToken {
					skip++
				} else if tt == html.EndTagToken && skip > 0 {
					skip--
				}
				continue
			}
			if skip > 0 {
				continue
			}
			switch tag {
			case "br":
				b.WriteByte('\n')
			case "p", "div", "section", "article", "header", "footer", "table", "ul", "ol", "blockquote", "pre", "main", "nav", "aside", "form":
				nl(2)
			case "tr", "dt", "dd", "figcaption":
				nl(1)
			case "td", "th":
				if !start {
					b.WriteString(" | ")
				}
			case "li":
				if start {
					nl(1)
					b.WriteString("- ")
				}
			case "h1", "h2", "h3", "h4", "h5", "h6":
				nl(2)
				if start {
					b.WriteString(strings.Repeat("#", int(tag[1]-'0')) + " ")
				}
			case "a":
				if start && hasAttr {
					href = ""
					for {
						k, v, more := z.TagAttr()
						if string(k) == "href" {
							href = string(v)
						}
						if !more {
							break
						}
					}
				} else if !start && href != "" && !strings.HasPrefix(href, "#") && !strings.HasPrefix(href, "javascript:") {
					b.WriteString(" (" + href + ")")
					href = ""
				}
			case "img":
				for hasAttr {
					k, v, more := z.TagAttr()
					if string(k) == "alt" && strings.TrimSpace(string(v)) != "" {
						b.WriteString("[image: " + strings.TrimSpace(string(v)) + "]")
					}
					if !more {
						break
					}
				}
			}
		}
	}
}

var (
	spaceRe    = regexp.MustCompile(`[ \t\r\n\f]+`)
	blankLines = regexp.MustCompile(`\n[ \t]*\n(?:[ \t]*\n)+`)
	lineEnds   = regexp.MustCompile(`[ \t]+\n`)
)

func tidy(s string) string {
	s = lineEnds.ReplaceAllString(s, "\n")
	s = blankLines.ReplaceAllString(s, "\n\n")
	return strings.TrimSpace(s)
}
