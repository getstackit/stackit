package config

import (
	"fmt"
	"strconv"
	"strings"
)

// docSectionMapping maps section names to their documentation groupings.
// Some sections are grouped together in docs (e.g., "undo" and "concurrency" -> "Other settings").
var docSectionMapping = map[string]string{
	SectionConcurrency: SectionUndo, // Group with "Other settings"
}

// GenerateConfigDocs generates markdown documentation for all configuration options.
// This is used to generate the config reference documentation.
func GenerateConfigDocs() string {
	var sb strings.Builder

	// Track which sections we've already written
	written := make(map[string]bool)

	for _, section := range Sections {
		// Skip sections without docs title
		if section.DocsTitle == "" {
			continue
		}

		// Skip if already written (due to grouping)
		if written[section.Name] {
			continue
		}

		fmt.Fprintf(&sb, "## %s\n\n", section.DocsTitle)

		// Get options for this section
		opts := GetOptionsForSection(section.Name)

		// Also include options from sections that map to this one
		for mappedSection, target := range docSectionMapping {
			if target == section.Name {
				opts = append(opts, GetOptionsForSection(mappedSection)...)
				written[mappedSection] = true
			}
		}

		for _, opt := range opts {
			// Skip hooks since they're documented separately
			if opt.Section == SectionHooks {
				continue
			}
			writeOptionDocs(&sb, &opt)
		}

		written[section.Name] = true
	}

	return sb.String()
}

func writeOptionDocs(sb *strings.Builder, opt *Option) {
	key := opt.CLIKey()
	title := opt.YAMLPath
	if title == "" {
		title = key
	}
	fmt.Fprintf(sb, "### %s\n\n", title)
	fmt.Fprintf(sb, "%s\n\n", opt.Description)
	if opt.Comment != "" {
		fmt.Fprintf(sb, "%s\n\n", opt.Comment)
	}

	fmt.Fprintf(sb, "- **Type** `%s`\n", opt.Type)
	if opt.GitKey != "" {
		fmt.Fprintf(sb, "- **Git key** `%s`\n", opt.GitKey)
	}
	if opt.YAMLPath != "" {
		fmt.Fprintf(sb, "- **Project path** `%s`\n", opt.YAMLPath)
	}
	if opt.Default == nil || opt.Default == "" {
		sb.WriteString("- **Default** (not set)\n")
	} else {
		fmt.Fprintf(sb, "- **Default** `%v`\n", opt.Default)
	}
	if opt.Type == Int {
		fmt.Fprintf(sb, "- **Minimum** `%d`\n", opt.Min)
	}
	if len(opt.ValidValues) > 0 {
		fmt.Fprintf(sb, "- **Options** `%s`\n", strings.Join(opt.ValidValues, "`, `"))
	}
	sb.WriteString("\n")
	if key == "" {
		return
	}

	if opt.Type == StringList {
		sb.WriteString("Personal and team entries are combined. Duplicate entries appear once.\n\n")
		key += ".add"
	}
	if example := formatDocExampleValue(opt); example != "" {
		fmt.Fprintf(sb, "```bash\nstackit config set %s %s\n```\n\n", key, example)
	}
}

func formatDocExampleValue(opt *Option) string {
	value := opt.CLIExample
	if value == "" {
		value = opt.Example
		if opt.Type == StringList {
			value, _, _ = strings.Cut(value, ",")
		}
	}
	if value == "" {
		switch v := opt.Default.(type) {
		case bool:
			return strconv.FormatBool(!v)
		case int:
			return strconv.Itoa(v)
		case string:
			value = v
		}
	}
	if strings.ContainsAny(value, " {}") {
		return strconv.Quote(value)
	}
	return value
}
