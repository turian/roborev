package augment

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/roborev-dev/roborev/internal/config"
	"github.com/roborev-dev/roborev/internal/mcp"
)

// MCPContextEngine wraps Augment's Context Engine MCP tool(s).
//
// It maintains a single stdio MCP server process and serializes tool calls.
// This is deliberate: the stdio transport is easiest to implement correctly
// when used sequentially.
type MCPContextEngine struct {
	mu sync.Mutex

	currentCommand string
	currentArgs    string // joined for change detection
	client         *mcp.StdioClient
}

func NewMCPContextEngine() *MCPContextEngine {
	return &MCPContextEngine{}
}

func (e *MCPContextEngine) Close() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.client == nil {
		return nil
	}
	err := e.client.Close()
	e.client = nil
	e.currentCommand = ""
	e.currentArgs = ""
	return err
}

func (e *MCPContextEngine) ensureClientLocked(cfg config.ResolvedAugmentMCPConfig) {
	argsKey := strings.Join(cfg.Args, "\x00")
	if e.client != nil && e.currentCommand == cfg.Command && e.currentArgs == argsKey {
		return
	}
	if e.client != nil {
		_ = e.client.Close()
		e.client = nil
	}
	e.client = mcp.NewStdioClient(cfg.Command, cfg.Args)
	e.currentCommand = cfg.Command
	e.currentArgs = argsKey
}

// CodebaseRetrieval calls Augment's `codebase-retrieval` tool.
//
// The auggie CLI provides this tool when started with:
//
//	auggie --mcp --mcp-auto-workspace
//
// When --mcp-auto-workspace is enabled, the tool accepts directory_path.
func (e *MCPContextEngine) CodebaseRetrieval(ctx context.Context, cfg config.ResolvedAugmentMCPConfig, repoPath, informationRequest string) (string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	e.ensureClientLocked(cfg)

	args := map[string]any{
		"information_request": informationRequest,
		"directory_path":      repoPath,
	}
	res, err := e.client.CallTool(ctx, "codebase-retrieval", args)
	if err != nil {
		return "", err
	}
	if res.IsError {
		return "", fmt.Errorf("augment mcp: codebase-retrieval returned isError=true")
	}

	var sb strings.Builder
	for _, c := range res.Content {
		if c.Type != "text" {
			continue
		}
		text := strings.TrimSpace(c.Text)
		if text == "" {
			continue
		}
		if sb.Len() > 0 {
			sb.WriteString("\n\n")
		}
		sb.WriteString(text)
	}
	return sb.String(), nil
}
