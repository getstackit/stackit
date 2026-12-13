package submit

import (
	"fmt"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/tui/style"
)

const defaultSubmitWidth = 80

// ellipsis marks elided text everywhere in submit formatting.
const ellipsis = "…"

// TruncateMiddle shortens plain text s to maxWidth display cells, preserving
// both ends.
func TruncateMiddle(s string, maxWidth int) string {
	if maxWidth <= 0 {
		return ""
	}
	if lipgloss.Width(s) <= maxWidth {
		return s
	}
	ellipsisWidth := lipgloss.Width(ellipsis)
	if maxWidth <= ellipsisWidth {
		return ansi.Truncate(s, maxWidth, "")
	}

	available := maxWidth - ellipsisWidth
	leftWidth := (available + 1) / 2
	rightWidth := available / 2

	left := ansi.Truncate(s, leftWidth, "")
	right := ansi.TruncateLeft(s, lipgloss.Width(s)-rightWidth, "")
	// TruncateLeft keeps a wide rune that straddles the cut, which would push
	// the result one cell past maxWidth; drop leading runes until it fits.
	for right != "" && lipgloss.Width(right) > rightWidth {
		_, size := utf8.DecodeRuneInString(right)
		right = right[size:]
	}
	return left + ellipsis + right
}

// displayName is the branch name terminal rows show for item.
func (item Item) displayName() string {
	if item.DisplayName != "" {
		return item.DisplayName
	}
	return style.DisplayBranchName(item.BranchName)
}

// FormatCompactRow renders a single submit progress row.
func FormatCompactRow(item Item, width int, spinnerView string, styles Styles) string {
	if width <= 0 {
		width = defaultSubmitWidth
	}

	icon, detail := rowParts(item, spinnerView, styles)
	prefix := "  "
	if item.IsCurrent {
		prefix = "● "
	}
	// Reserve branch identity before allocating space to a long error/status.
	reservedName := min(24, max(1, width/3))
	detail = ansi.Truncate(detail, max(0, width-lipgloss.Width(prefix+icon+" ")-reservedName-1), ellipsis)
	fixedWidth := lipgloss.Width(prefix+icon+" ") + lipgloss.Width(detail) + 1
	nameWidth := max(1, width-fixedWidth)
	plainName := TruncateMiddle(item.displayName(), nameWidth)
	name := styles.BranchStyle.Render(plainName)

	if detail == "" {
		return ansi.Truncate(prefix+icon+" "+name, width, "")
	}
	prefixWidth := lipgloss.Width(prefix+icon+" ") + lipgloss.Width(plainName)
	gapWidth := max(1, width-prefixWidth-lipgloss.Width(detail))
	return ansi.Truncate(prefix+icon+" "+name+strings.Repeat(" ", gapWidth)+detail, width, "")
}

// FormatSoloRow renders the progress row for a single-branch submit. The branch
// name is omitted — the plan line already named it — so the row is just the
// status icon and detail (e.g. "  ✓ #1270 created").
func FormatSoloRow(item Item, spinnerView string, styles Styles) string {
	icon, detail := rowParts(item, spinnerView, styles)
	if detail == "" {
		return "  " + icon
	}
	return "  " + icon + " " + detail
}

func rowParts(item Item, spinnerView string, styles Styles) (string, string) {
	switch item.Status {
	case StatusSubmitting:
		detail := "creating"
		if item.Action == ActionUpdate {
			detail = "updating"
		}
		return spinnerView, styles.SpinnerStyle.Render(detail)
	case StatusSyncing:
		return spinnerView, styles.SpinnerStyle.Render("syncing")
	case StatusDone:
		detail := pastTense(item.Action)
		if ref := PRRef(item); ref != "" {
			detail = ref + " " + detail
		}
		return styles.DoneStyle.Render("✓"), styles.DoneStyle.Render(detail)
	case StatusError:
		return styles.ErrorStyle.Render("✗"), styles.ErrorStyle.Render(compactErrorText(item.Error))
	case StatusPending, "":
		if item.IsSkipped {
			reason := item.SkipReason
			if reason == "" {
				reason = "skipped"
			}
			return styles.DimStyle.Render("○"), styles.DimStyle.Render(reason)
		}
		detail := actionLabel(item.Action)
		if detail == "" {
			detail = "pending"
		}
		return styles.DimStyle.Render("○"), styles.DimStyle.Render(detail)
	default:
		return styles.DimStyle.Render("○"), styles.DimStyle.Render(string(item.Status))
	}
}

// maxErrorDetailWidth caps the error text shown in a progress row so a long
// git/gh message cannot shred the column layout mid-TUI.
const maxErrorDetailWidth = 60

// errorText is err's message, or a generic label when there is none.
func errorText(err error) string {
	if err == nil {
		return "failed"
	}
	return err.Error()
}

// compactErrorText flattens an error to its trimmed first line, truncated to
// fit a progress row. The full text still persists via FormatFailureSummary
// when the TUI exits, so nothing is lost.
func compactErrorText(err error) string {
	detail, _, _ := strings.Cut(errorText(err), "\n")
	detail = strings.TrimSpace(detail)
	if detail == "" {
		detail = errorText(nil)
	}
	return TruncateMiddle(detail, maxErrorDetailWidth)
}

func actionLabel(action engine.SubmitAction) string {
	switch action {
	case ActionCreate:
		return "create"
	case ActionUpdate:
		return "update"
	default:
		return string(action)
	}
}

func pastTense(action engine.SubmitAction) string {
	switch action {
	case ActionCreate:
		return "created"
	case ActionUpdate:
		return "updated"
	default:
		return "done"
	}
}

// PRRef returns a display PR number, deriving it from URL when necessary.
func PRRef(item Item) string {
	if item.PRNumber != nil {
		return fmt.Sprintf("#%d", *item.PRNumber)
	}
	if n, ok := prNumberFromURL(item.URL); ok {
		return fmt.Sprintf("#%d", n)
	}
	return ""
}

func prNumberFromURL(raw string) (int, bool) {
	if raw == "" {
		return 0, false
	}
	u, err := url.Parse(raw)
	if err != nil {
		return 0, false
	}
	base := path.Base(u.Path)
	if base == "." || base == "/" {
		return 0, false
	}
	n, err := strconv.Atoi(base)
	return n, err == nil
}

// hyperlink wraps text in an OSC 8 terminal hyperlink escape sequence.
// Terminals without OSC 8 support ignore the sequence and show the plain text.
func hyperlink(url, text string) string {
	return "\x1b]8;;" + url + "\x1b\\" + text + "\x1b]8;;\x1b\\"
}

// FormatFinalList renders the persisted post-submit result: one row per
// branch with its final status, the row hyperlinked to its PR. Raw URL lines
// print only for newly created PRs — those are the ones the user needs to
// open; updated PRs rarely need their URL re-pasted.
func FormatFinalList(items []Item) string {
	rows := make([]string, 0, len(items))
	for _, item := range items {
		name := item.displayName()
		marker := ""
		if item.IsCurrent {
			marker = "● "
		}
		switch item.Status {
		case StatusError:
			rows = append(rows, marker+fmt.Sprintf("✗ %s — %s", name, errorText(item.Error)))

		case StatusDone:
			detail := pastTense(item.Action)
			if ref := PRRef(item); ref != "" {
				detail = ref + " " + detail
			}
			row := fmt.Sprintf("✓ %s %s", name, detail)
			if item.URL != "" {
				row = hyperlink(item.URL, row)
			}
			if item.Action == ActionCreate && item.URL != "" {
				row += "\n     " + item.URL
			}
			rows = append(rows, marker+row)

		default:
			// Not a terminal state: nothing was submitted for this branch, so
			// there is no result to persist. An all-pending list stays empty,
			// which lets completionSummary fall back to the plan view.
		}
	}
	return strings.Join(rows, "\n")
}

// FormatSoloSummary renders the post-submit result for a single-branch submit:
// the PR ref and action on one line, the URL on the next, both indented. Unlike
// the stack summary there is no "Pull requests" header — one PR needs no list.
func FormatSoloSummary(items []Item) string {
	for _, item := range items {
		if item.URL == "" || item.Status != StatusDone {
			continue
		}
		label := strings.TrimSpace(PRRef(item) + " " + pastTense(item.Action))
		return "  " + label + "\n  " + item.URL
	}
	return ""
}

// FormatClosingSummary renders the one-line run summary: counts by outcome
// plus elapsed time, e.g. "✓ 1 created, 2 updated, 4 unchanged (6.2s)".
func FormatClosingSummary(items []Item, skipped int, elapsed time.Duration) string {
	var created, updated, failed int
	for _, item := range items {
		switch {
		case item.Status == StatusError:
			failed++
		case item.Status == StatusDone && item.Action == ActionCreate:
			created++
		case item.Status == StatusDone && item.Action == ActionUpdate:
			updated++
		}
	}

	parts := make([]string, 0, 4)
	if created > 0 {
		parts = append(parts, fmt.Sprintf("%d created", created))
	}
	if updated > 0 {
		parts = append(parts, fmt.Sprintf("%d updated", updated))
	}
	if failed > 0 {
		parts = append(parts, fmt.Sprintf("%d failed", failed))
	}
	if skipped > 0 {
		parts = append(parts, fmt.Sprintf("%d unchanged", skipped))
	}
	if len(parts) == 0 {
		return ""
	}

	icon := "✓"
	if failed > 0 {
		icon = "✗"
	}
	line := icon + " " + strings.Join(parts, ", ")
	if elapsed > 0 {
		line += " (" + formatElapsed(elapsed) + ")"
	}
	return line
}

// FormatOutcomeSummary renders the compact completion message used by the
// normal submit experience. It deliberately omits unchanged branches and the
// per-branch audit trail; --verbose retains those details.
func FormatOutcomeSummary(items []Item, elapsed time.Duration) string {
	var created, updated, failed int
	for _, item := range items {
		switch {
		case item.Status == StatusError:
			failed++
		case item.Status == StatusDone && item.Action == ActionCreate:
			created++
		case item.Status == StatusDone && item.Action == ActionUpdate:
			updated++
		}
	}

	parts := make([]string, 0, 3)
	if created > 0 {
		parts = append(parts, fmt.Sprintf("opened %d %s", created, pluralPR(created)))
	}
	if updated > 0 {
		parts = append(parts, fmt.Sprintf("updated %d %s", updated, pluralPR(updated)))
	}
	if failed > 0 {
		parts = append(parts, fmt.Sprintf("%d %s failed", failed, pluralPR(failed)))
	}
	if len(parts) == 0 {
		return ""
	}

	icon := "✓"
	if failed > 0 {
		icon = "✗"
	}
	line := icon + " " + strings.ToUpper(parts[0][:1]) + parts[0][1:]
	if len(parts) > 1 {
		line += " · " + strings.Join(parts[1:], " · ")
	}
	if elapsed > 0 {
		line += " (" + formatElapsed(elapsed) + ")"
	}
	return line
}

// PRLinkMode controls whether PR references are rendered as terminal hyperlinks.
type PRLinkMode int

const (
	// PRLinksHyperlink wraps PR references in OSC 8 hyperlinks, for terminals.
	PRLinksHyperlink PRLinkMode = iota
	// PRLinksPlain emits bare references and full branch names, for pipes, CI
	// logs and agents that pass the names back to `stackit checkout`.
	PRLinksPlain
)

// FormatPRResults preserves branch-to-PR identity after the progress rows clear.
// New PRs include a copyable URL; updated PRs retain a linked reference.
// Terminal output shortens branch names; plain output keeps them in full.
func FormatPRResults(items []Item, links PRLinkMode) string {
	rows := make([]string, 0, len(items))
	for _, item := range items {
		if item.Status != StatusDone {
			continue
		}
		name := item.BranchName
		if links == PRLinksHyperlink {
			name = item.displayName()
		}
		ref := PRRef(item)
		if item.Action == ActionCreate && item.URL != "" {
			rows = append(rows, strings.TrimSpace(name+"  "+ref)+"  "+item.URL)
			continue
		}
		if links == PRLinksHyperlink && ref != "" && item.URL != "" {
			ref = hyperlink(item.URL, ref)
		}
		if ref == "" {
			rows = append(rows, name+"  "+pastTense(item.Action))
			continue
		}
		rows = append(rows, name+"  "+ref+" "+pastTense(item.Action))
	}
	if len(rows) == 0 {
		return ""
	}
	return "  " + strings.Join(rows, "\n  ")
}

func pluralPR(count int) string {
	if count == 1 {
		return "PR"
	}
	return "PRs"
}

// formatElapsed renders a duration compactly: "6.2s" under a minute, "1m23s" above.
func formatElapsed(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%.1fs", d.Seconds())
	}
	return d.Round(time.Second).String()
}

// FormatFailureSummary renders failed branches with their errors. The progress
// view is cleared when the TUI exits, so failures must be re-emitted as
// persistent output or they vanish from the terminal.
func FormatFailureSummary(items []Item) string {
	rows := make([]string, 0, len(items))
	for _, item := range items {
		if item.Status != StatusError {
			continue
		}
		rows = append(rows, fmt.Sprintf("✗ %s — %s", item.displayName(), errorText(item.Error)))
	}
	if len(rows) == 0 {
		return ""
	}
	return strings.Join(rows, "\n")
}
