package style

import (
	"strconv"
	"strings"
	"unicode"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yuin/goldmark/v2/ast"
	"github.com/yuin/goldmark/v2/extension"
	ext "github.com/yuin/goldmark/v2/extension/ast"
	"github.com/yuin/goldmark/v2/parser"
)

var markdownParser = parser.New(parser.WithExtensions(extension.NewGFMParser()))

// RenderMarkdown formats stack descriptions and commit bodies for a terminal.
// Code blocks are literal text. Links and images never load remote content.
func RenderMarkdown(content string) string {
	if content == "" {
		return ""
	}
	source := markdownSource(strings.ReplaceAll(content, "\r\n", "\n"))
	doc := markdownParser.Parse(source)
	return source.blocks(doc, 80)
}

type markdownSource []byte

// Only styles generated here should be able to control the terminal. Filter
// after decoding character references, including those in untrusted commits.
func literal(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\t' || r == '\n' {
			return r
		}
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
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
			if hasBlankPreviousLines(n) {
				out.WriteByte('\n')
			}
		}
		out.WriteString(s)
	}
	return out.String()
}

func hasBlankPreviousLines(n ast.Node) bool {
	block, ok := n.(ast.BlockNode)
	return ok && block.HasBlankPreviousLines()
}

func (src markdownSource) block(n ast.Node, width int) string {
	switch node := n.(type) {
	case *ast.List:
		return src.list(node, width)
	case *ast.Blockquote:
		return prefixLines(src.blocks(n, max(1, width-2)), "│ ", "│ ")
	case *ast.CodeBlock:
		code := strings.TrimSuffix(literal(node.Value.Str(src)), "\n")
		code = strings.ReplaceAll(code, "\t", "    ")
		return prefixLines(ansi.Hardwrap(code, max(1, width-4), true), "    ", "    ")
	case *ast.ThematicBreak:
		return strings.Repeat("─", min(40, width))
	case *ast.HTMLBlock:
		// Keep literal HTML visible without interpreting it.
		return ansi.Wrap(strings.TrimSpace(literal(node.Value.Str(src))), width, "")
	case *ext.Table, *ext.TableBody:
		return src.blocks(n, width)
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
	return ansi.Wrap(taskMarker(n)+src.inlines(n, style), width, "")
}

// taskMarker returns the checkbox for a block that opens a task list item. The
// parser records the state on the item and drops the checkbox from its text.
func taskMarker(n ast.Node) string {
	if n.Parent() == nil || n.PreviousSibling() != nil {
		return ""
	}
	status, ok := extension.TaskStatusOf(n.Parent())
	switch {
	case !ok:
		return ""
	case status == extension.TaskStatusCompleted:
		return "[x] "
	default:
		return "[ ] "
	}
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
			out.WriteString(style.Render(literal(node.Value.Value(src))))
			if node.HardLineBreak() {
				out.WriteByte('\n')
			} else if node.SoftLineBreak() {
				out.WriteByte(' ')
			}
		case *ast.Strong:
			out.WriteString(src.inlines(n, style.Bold(true)))
		case *ast.Emphasis:
			out.WriteString(src.inlines(n, style.Italic(true)))
		case *ext.Strikethrough:
			out.WriteString(src.inlines(n, style.Strikethrough(true)))
		case *ast.CodeSpan:
			out.WriteString(style.Foreground(lipgloss.Color(ColorAccent)).Render(literal(node.Value.Value(src))))
		case *ast.AutoLink:
			out.WriteString(style.Underline(true).Render(literal(node.Label.Value(src))))
		case *ast.Link:
			label := src.inlines(n, style.Underline(true))
			out.WriteString(label)
			if url := literal(node.Destination.Value(src)); url != "" && url != ansi.Strip(label) {
				out.WriteString(" (" + url + ")")
			}
		case *ast.Image:
			out.WriteString(src.inlines(n, style))
		case *ast.RawHTML:
			out.WriteString(literal(node.Value.Value(src)))
		}
	}
	return out.String()
}
