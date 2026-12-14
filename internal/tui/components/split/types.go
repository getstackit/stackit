// Package split provides the split type picker and commit editor.
package split

// Style specifies the split mode
// Note: This mirrors split.Style from actions/split to avoid import cycles.
// Callers convert between the two types.
type Style string

// Style constants
const (
	StyleCommit Style = "commit"
	StyleHunk   Style = "hunk"
	StyleFile   Style = "file"
)

// Direction specifies where the new branch should be placed
// Note: This mirrors split.Direction from actions/split to avoid import cycles.
type Direction string

// Direction constants
const (
	DirectionBelow Direction = "below"
	DirectionAbove Direction = "above"
)

// TypeChoice represents an available split type option
type TypeChoice struct {
	Style       Style
	Label       string
	Description string
	Available   bool
}

// Result records the selected split style or cancellation.
type Result struct {
	Style    Style
	Canceled bool
}
