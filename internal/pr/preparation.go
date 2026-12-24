package pr

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/getstackit/stackit/internal/git"
)

const preparationKey = "Stackit-Preparation: "

// Revision pins a short branch name to a commit.
type Revision struct {
	Branch string `json:"branch"`
	SHA    string `json:"sha"`
}

// Member identifies an original pull request in review order.
type Member struct {
	Revision
	PR   git.PRNumber `json:"pr"`
	Base string       `json:"base"`
}

// Preparation is the immutable claim stored on the consolidation commit.
type Preparation struct {
	Version    int      `json:"version"`
	Repository string   `json:"repository"`
	Base       Revision `json:"base"`
	Members    []Member `json:"members"`
}

var fullOID = regexp.MustCompile("^[a-f0-9]{40}([a-f0-9]{24})?$")

// FullOID excludes revision expressions and abbreviated object IDs.
func FullOID(s string) bool { return fullOID.MatchString(s) }

// UtilityBranch is stable across trunk advances, including racing preparations.
func (p Preparation) UtilityBranch() string {
	p.Base.SHA = ""
	data, _ := json.Marshal(p)
	return fmt.Sprintf("stack-merge-external-%x", sha256.Sum256(data))
}

// Trailer returns the canonical single-line encoding.
func (p Preparation) Trailer() string {
	data, _ := json.Marshal(p)
	return preparationKey + string(data)
}

// ParsePreparation rejects duplicate keys, noncanonical or conflicting records.
// Callers must also validate refs, ancestry and PR identity against the remote.
func ParsePreparation(message string) (Preparation, error) {
	var p Preparation
	line := strings.TrimSpace(message)
	if i := strings.LastIndexByte(line, '\n'); i >= 0 {
		line = line[i+1:]
	}
	data, ok := strings.CutPrefix(line, preparationKey)
	if !ok || strings.Count(strings.ToLower(message), "stackit-preparation:") != 1 ||
		json.Unmarshal([]byte(data), &p) != nil || p.Trailer() != line || p.Version != 1 ||
		p.Repository == "" || p.Base.Branch == "" || !FullOID(p.Base.SHA) || len(p.Members) == 0 {
		return Preparation{}, errors.New("missing or invalid Stackit preparation")
	}
	parent := p.Base.Branch
	branches := map[string]bool{parent: true, p.UtilityBranch(): true}
	numbers := map[git.PRNumber]bool{}
	for _, m := range p.Members {
		if m.Base != parent || m.Branch == "" || branches[m.Branch] || m.PR <= 0 || numbers[m.PR] || !FullOID(m.SHA) || len(m.SHA) != len(p.Base.SHA) {
			return Preparation{}, errors.New("invalid preparation member chain")
		}
		parent = m.Branch
		numbers[m.PR] = true
		branches[parent] = true
	}
	return p, nil
}
