package style

import (
	"strconv"
	"strings"
	"unicode"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	ext "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

var markdownParser = goldmark.New(goldmark.WithExtensions(extension.GFM)).Parser()

// RenderMarkdown formats stack descriptions and commit bodies for a terminal.
// Code blocks are literal text. Links and images never load remote content.
func RenderMarkdown(content string) string {
	if content == "" {
		return ""
	}
	source := markdownSource(strings.ReplaceAll(content, "\r\n", "\n"))
	doc := markdownParser.Parse(text.NewReader(source))
	return source.blocks(doc, 80)
}

type markdownSource []byte

// Only styles generated here should be able to control the terminal. Filter
// after decoding character references, including those in untrusted commits.
func literal(s []byte) string {
	return strings.Map(func(r rune) rune {
		if r == '\t' || r == '\n' {
			return r
		}
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, string(s))
}

func (src markdownSource) blocks(parent ast.Node, width int) string {
	var out strings.Builder
	for n := parent.FirstChild(); n != nil; n = n.NextSibling() {
		s := src.block(n, width)
		if s == "" {
			continue
		}
		if out.Len() > 0 {
			out.WriteByte('\n')
			if n.HasBlankPreviousLines() {
				out.WriteByte('\n')
			}
		}
		out.WriteString(s)
	}
	return out.String()
}

func (src markdownSource) block(n ast.Node, width int) string {
	switch node := n.(type) {
	case *ast.List:
		return src.list(node, width)
	case *ast.Blockquote:
		return prefixLines(src.blocks(n, max(1, width-2)), "│ ", "│ ")
	case *ast.CodeBlock, *ast.FencedCodeBlock:
		code := strings.TrimSuffix(literal(n.Lines().Value(src)), "\n")
		code = strings.ReplaceAll(code, "\t", "    ")
		return prefixLines(ansi.Hardwrap(code, max(1, width-4), true), "    ", "    ")
	case *ast.ThematicBreak:
		return strings.Repeat("─", min(40, width))
	case *ast.HTMLBlock:
		// Keep literal HTML visible without interpreting it.
		raw := literal(node.Lines().Value(src))
		if node.HasClosure() {
			raw += literal(node.ClosureLine.Value(src))
		}
		return ansi.Wrap(strings.TrimSpace(raw), width, "")
	case *ext.Table:
		return src.blocks(node, width)
	case *ext.TableHeader, *ext.TableRow:
		cells := make([]string, 0, n.ChildCount())
		for cell := n.FirstChild(); cell != nil; cell = cell.NextSibling() {
			cells = append(cells, src.inlines(cell, lipgloss.NewStyle().Bold(n.Kind() == ext.KindTableHeader)))
		}
		return ansi.Wrap(strings.Join(cells, " │ "), width, "")
	}
	style := lipgloss.NewStyle()
	if n.Kind() == ast.KindHeading {
		style = style.Bold(true).Foreground(lipgloss.Color(ColorPrimary))
	}
	return ansi.Wrap(src.inlines(n, style), width, "")
}

func prefixLines(s, first, rest string) string {
	return first + strings.ReplaceAll(s, "\n", "\n"+rest)
}

func (src markdownSource) list(list *ast.List, width int) string {
	var out strings.Builder
	number := list.Start
	for item := list.FirstChild(); item != nil; item = item.NextSibling() {
		if out.Len() > 0 {
			out.WriteByte('\n')
		}
		marker := "• "
		if list.IsOrdered() {
			marker = strconv.Itoa(number) + ". "
			number++
		}
		indent := lipgloss.Width(marker)
		content := src.blocks(item, max(1, width-indent))
		out.WriteString(prefixLines(content, marker, strings.Repeat(" ", indent)))
	}
	return out.String()
}

func (src markdownSource) inlines(parent ast.Node, style lipgloss.Style) string {
	var out strings.Builder
	for n := parent.FirstChild(); n != nil; n = n.NextSibling() {
		switch node := n.(type) {
		case *ast.Text:
			value := node.Value(src)
			if !node.IsRaw() {
				value = util.ResolveEntityNames(util.ResolveNumericReferences(util.UnescapePunctuations(value)))
			}
			out.WriteString(style.Render(literal(value)))
			if node.HardLineBreak() {
				out.WriteByte('\n')
			} else if node.SoftLineBreak() {
				out.WriteByte(' ')
			}
		case *ast.String:
			out.WriteString(style.Render(literal(node.Value)))
		case *ast.Emphasis:
			if node.Level == 2 {
				out.WriteString(src.inlines(n, style.Bold(true)))
			} else {
				out.WriteString(src.inlines(n, style.Italic(true)))
			}
		case *ext.Strikethrough:
			out.WriteString(src.inlines(n, style.Strikethrough(true)))
		case *ext.TaskCheckBox:
			if node.IsChecked {
				out.WriteString("[x] ")
			} else {
				out.WriteString("[ ] ")
			}
		case *ast.CodeSpan:
			out.WriteString(src.inlines(n, style.Foreground(lipgloss.Color(ColorAccent))))
		case *ast.AutoLink:
			out.WriteString(style.Underline(true).Render(literal(node.Label(src))))
		case *ast.Link:
			label := src.inlines(n, style.Underline(true))
			out.WriteString(label)
			if url := literal(node.Destination); url != "" && url != ansi.Strip(label) {
				out.WriteString(" (" + url + ")")
			}
		case *ast.Image:
			out.WriteString(src.inlines(n, style))
		case *ast.RawHTML:
			out.WriteString(literal(node.Segments.Value(src)))
		}
	}
	return out.String()
}
