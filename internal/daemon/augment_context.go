package daemon

import (
	"context"
	"fmt"
	"log"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/roborev-dev/roborev/internal/config"
	gitpkg "github.com/roborev-dev/roborev/internal/git"
	"github.com/roborev-dev/roborev/internal/prompt"
	"github.com/roborev-dev/roborev/internal/storage"
)

func (wp *WorkerPool) maybeAddAugmentContext(ctx context.Context, globalCfg *config.Config, job *storage.ReviewJob, basePrompt string) string {
	resolved := config.ResolveAugmentMCP(job.RepoPath, globalCfg)
	if !resolved.Enabled {
		return basePrompt
	}
	if wp.augmentMCP == nil {
		return basePrompt
	}

	// Only apply to prompts constructed from git/diffs. Prompt-native jobs already
	// provide an explicit prompt.
	if job.UsesStoredPrompt() {
		return basePrompt
	}

	remaining := prompt.MaxPromptSize - len(basePrompt)
	if remaining <= 0 {
		return basePrompt
	}
	maxInsert := resolved.MaxBytes
	if maxInsert <= 0 {
		return basePrompt
	}
	if maxInsert > remaining {
		maxInsert = remaining
	}
	// If there's no room for anything meaningful, skip.
	if maxInsert < 256 {
		return basePrompt
	}

	files := wp.changedFilesForJob(job)
	query := buildAugmentInformationRequest(job, files)

	reqCtx, cancel := context.WithTimeout(ctx, resolved.Timeout)
	defer cancel()

	text, err := wp.augmentMCP.CodebaseRetrieval(reqCtx, resolved, job.RepoPath, query)
	if err != nil {
		log.Printf("augment_mcp: job %d: retrieval failed: %v", job.ID, err)
		return basePrompt
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return basePrompt
	}

	body := fmt.Sprintf("Query:\n%s\n\nResults:\n%s", query, text)
	body = truncateUTF8(body, maxInsert)
	return prompt.InsertContextSection(basePrompt, "Augment Context Engine", body)
}

func (wp *WorkerPool) changedFilesForJob(job *storage.ReviewJob) []string {
	var files []string
	if job.DiffContent != nil {
		files = parseDiffFiles(*job.DiffContent)
	} else if gitpkg.IsRange(job.GitRef) {
		f, err := gitpkg.GetRangeFilesChanged(job.RepoPath, job.GitRef)
		if err == nil {
			files = f
		}
	} else if strings.TrimSpace(job.GitRef) != "" {
		f, err := gitpkg.GetFilesChanged(job.RepoPath, job.GitRef)
		if err == nil {
			files = f
		}
	}

	// Sort/dedupe for stable queries.
	if len(files) == 0 {
		return nil
	}
	sort.Strings(files)
	files = slicesCompactStrings(files)
	return files
}

func buildAugmentInformationRequest(job *storage.ReviewJob, changedFiles []string) string {
	rt := strings.TrimSpace(job.ReviewType)
	if rt == "" || config.IsDefaultReviewType(rt) {
		rt = "review"
	}

	var sb strings.Builder
	sb.WriteString("Retrieve code context to support a ")
	sb.WriteString(rt)
	sb.WriteString(" code review.\n")
	if s := strings.TrimSpace(job.CommitSubject); s != "" {
		sb.WriteString("Commit subject: ")
		sb.WriteString(s)
		sb.WriteString("\n")
	}
	if ref := strings.TrimSpace(job.GitRef); ref != "" {
		sb.WriteString("Git ref: ")
		sb.WriteString(ref)
		sb.WriteString("\n")
	}
	if len(changedFiles) > 0 {
		sb.WriteString("Changed files:\n")
		for _, f := range changedFiles {
			sb.WriteString("- ")
			sb.WriteString(f)
			sb.WriteString("\n")
		}
	}
	sb.WriteString("\nFind the most relevant surrounding code needed to review these changes: definitions/types, callers, tests, and configuration. Return concise snippets with file paths and line ranges.\n")
	return sb.String()
}

func parseDiffFiles(diff string) []string {
	// Parse unified diffs by looking for: diff --git a/<path> b/<path>
	// We prefer the b/<path> side.
	var out []string
	seen := make(map[string]bool)
	for _, line := range strings.Split(diff, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "diff --git ") {
			continue
		}
		// diff --git a/foo b/foo
		parts := strings.Fields(line)
		if len(parts) < 4 {
			continue
		}
		b := strings.TrimPrefix(parts[3], "b/")
		if b == "" {
			continue
		}
		if !seen[b] {
			seen[b] = true
			out = append(out, b)
		}
	}
	return out
}

func truncateUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	b := []byte(s)
	b = b[:maxBytes]
	for len(b) > 0 && !utf8.Valid(b) {
		b = b[:len(b)-1]
	}
	return string(b) + "\n\n[truncated]"
}

func slicesCompactStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := in[:0]
	var prev string
	for i, s := range in {
		if i == 0 || s != prev {
			out = append(out, s)
			prev = s
		}
	}
	return out
}
