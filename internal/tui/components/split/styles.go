package split

import (
	"github.com/getstackit/stackit/internal/tui/style"
)

// Styles contains styling for the split component using shared style types
type Styles struct {
	Header    style.HeaderStyles
	Selection style.SelectionStyles
	Common    style.CommonStyles
	Layout    style.LayoutStyles
}

// DefaultStyles returns the default styles for the split component
func DefaultStyles() Styles {
	return Styles{
		Header:    style.DefaultHeaderStyles(),
		Selection: style.DefaultSelectionStyles(),
		Common:    style.DefaultCommonStyles(),
		Layout:    style.DefaultLayoutStyles(),
	}
}
