package mergestatus

import (
	"fmt"
	"strings"
	"unicode"

	"github.com/charmbracelet/x/ansi"
)

// Line keeps remote titles and check names inside a single terminal row.
func Line(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, ansi.Strip(text))
}

func (e Entry) Label() string {
	if e.Number == 0 {
		return Line(e.Branch)
	}
	return Line(fmt.Sprintf("#%d  %s", e.Number, e.Title))
}

func (e Entry) Detail() string {
	if e.State == Waiting {
		return fmt.Sprintf("waiting on #%d", e.Parent)
	}
	if e.State == Ready {
		return "ready"
	}
	if e.State == Unpublished {
		return "unpublished"
	}
	if e.Reason == "ci_failing" {
		return "failed · " + Line(strings.Join(e.Failed, ", "))
	}
	if e.Reason == "ci_pending" {
		return "running · " + Line(strings.Join(e.Pending, ", "))
	}
	return strings.ReplaceAll(e.Reason, "_", " ")
}

func (s Stack) Next() string {
	e := s.Entries[0]
	switch {
	case e.Diverged:
		return "Compare local changes with GitHub before merging"
	case e.State == Unpublished:
		return "Review local changes before submitting"
	case e.State != Ready:
		return ""
	case e.Fork:
		return "Review the fork on GitHub"
	case !e.Local:
		return fmt.Sprintf("st get %d", e.Number)
	case s.Drainable > 1:
		for _, entry := range s.Entries[:s.Drainable] {
			if !entry.Local {
				return fmt.Sprintf("st get %d", s.Entries[s.Drainable-1].Number)
			}
		}
		return fmt.Sprintf("st merge drain --count %d --branch %s", s.Drainable, branchArg(s.Entries[s.Drainable-1].Branch))
	case s.Drainable > 0:
		return "st merge next --branch " + branchArg(e.Branch)
	default:
		return ""
	}
}

func branchArg(name string) string {
	if strings.Trim(name, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-._/") == "" {
		return name
	}
	return "'" + strings.ReplaceAll(name, "'", "'\\''") + "'"
}

func (r Report) Summary() string {
	count := 0
	for _, s := range r.Stacks {
		count += s.PRCount
	}
	return fmt.Sprintf("%s · %d ready to merge · %s", quantity(count, "PR"), r.Ready, quantity(len(r.Stacks), "stack"))
}

func quantity(n int, unit string) string {
	if n != 1 {
		unit += "s"
	}
	return fmt.Sprintf("%d %s", n, unit)
}

func (r Report) Text() string {
	var b strings.Builder
	if r.Warning != "" {
		fmt.Fprintln(&b, r.Warning)
	}
	if len(r.Stacks) == 0 {
		return b.String() + "No active stacks found.\n"
	}
	fmt.Fprintln(&b, r.Summary())
	for _, s := range r.Stacks {
		fmt.Fprintf(&b, "\n%s", Line(s.Root))
		if s.Scope != "" {
			fmt.Fprintf(&b, " · %s", Line(s.Scope))
		}
		if s.Drainable > 1 {
			fmt.Fprintf(&b, " · %d eligible to drain", s.Drainable)
		}
		fmt.Fprintln(&b)
		for _, e := range s.Entries {
			fmt.Fprintf(&b, "  %s%s  ·  %s", strings.Repeat("  ", e.Depth), e.Label(), e.Detail())
			if e.Author != "" {
				fmt.Fprintf(&b, " · @%s", Line(e.Author))
			}
			if e.Diverged {
				fmt.Fprint(&b, " · local differs")
			}
			if e.Threads > 0 {
				fmt.Fprintf(&b, " · %d unresolved", e.Threads)
			}
			fmt.Fprintln(&b)
		}
		if next := s.Next(); next != "" {
			fmt.Fprintf(&b, "  → %s\n", Line(next))
		}
	}
	return b.String()
}
