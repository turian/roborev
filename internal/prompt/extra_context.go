package prompt

import (
	"fmt"
	"strings"
)

// InsertContextSection inserts a markdown section ("## <title>") into an
// existing review prompt.
//
// It attempts to place the section before the "current change" section
// (current commit / commit range / uncommitted changes). If no anchor header is
// found, it appends the section at the end.
func InsertContextSection(basePrompt, title, body string) string {
	body = strings.TrimSpace(body)
	if body == "" {
		return basePrompt
	}
	section := fmt.Sprintf("## %s\n\n%s\n\n", title, body)

	anchors := []string{
		"## Current Commit",
		"## Commit Range",
		"## Uncommitted Changes",
	}
	for _, a := range anchors {
		if idx := strings.Index(basePrompt, a); idx != -1 {
			return basePrompt[:idx] + section + basePrompt[idx:]
		}
	}
	return basePrompt + "\n\n" + section
}
