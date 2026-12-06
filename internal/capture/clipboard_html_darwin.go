package capture

import (
	"bytes"
	"golang.org/x/net/html"
	"strings"
)

// clipboardHTMLText derives the plain-text pasteboard flavor without invoking
// AppKit's HTML importer. Tokenization never renders or loads external resources.
func clipboardHTMLText(data []byte) string {
	tokenizer := html.NewTokenizer(bytes.NewReader(data))
	var out strings.Builder
	var last rune
	space, pre := false, 0
	hidden, hiddenDepth := "", 0
	newline := func() {
		space = false
		if out.Len() > 0 && last != '\n' {
			out.WriteByte('\n')
			last = '\n'
		}
	}
	block := func(tag string) bool {
		switch tag {
		case "p", "div", "section", "article", "header", "footer", "aside", "main", "nav", "ul", "ol", "li", "dl", "dt", "dd", "blockquote", "h1", "h2", "h3", "h4", "h5", "h6", "pre", "table", "tr":
			return true
		}
		return false
	}
	for {
		kind := tokenizer.Next()
		switch kind {
		case html.ErrorToken:
			return strings.Trim(out.String(), "\n")
		case html.TextToken:
			if hidden != "" {
				continue
			}
			text := tokenizer.Text()
			if pre > 0 {
				out.Write(text)
				for _, r := range string(text) {
					last = r
				}
				continue
			}
			for _, r := range string(text) {
				switch r {
				case ' ', '\n', '\r', '\t', '\f':
					space = true
					continue
				}
				if space && out.Len() > 0 && last != '\n' && last != '\t' {
					out.WriteByte(' ')
				}
				space = false
				out.WriteRune(r)
				last = r
			}
		case html.StartTagToken, html.SelfClosingTagToken, html.EndTagToken:
			name, _ := tokenizer.TagName()
			tag := string(name)
			ending := kind == html.EndTagToken
			if hidden != "" {
				if tag == hidden {
					if ending {
						hiddenDepth--
					} else if kind == html.StartTagToken {
						hiddenDepth++
					}
					if hiddenDepth == 0 {
						hidden = ""
					}
				}
				continue
			}
			if !ending && kind == html.StartTagToken {
				switch tag {
				case "head", "script", "style", "template":
					hidden, hiddenDepth = tag, 1
					continue
				}
			}
			if block(tag) || tag == "br" || tag == "hr" {
				newline()
			}
			if tag == "pre" {
				if ending {
					if pre > 0 {
						pre--
					}
				} else {
					pre++
				}
			}
			if !ending && (tag == "td" || tag == "th") && out.Len() > 0 && last != '\n' && last != '\t' {
				out.WriteByte('\t')
				last = '\t'
				space = false
			}
		}
	}
}
