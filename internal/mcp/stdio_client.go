package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
)

// StdioClient is a minimal MCP (Model Context Protocol) JSON-RPC client that
// talks to a server over stdin/stdout.
//
// It is intentionally conservative:
//   - It supports only sequential request/response (one in-flight call).
//   - It ignores notifications.
//   - It implements the minimum handshake needed for tools/call.
//
// Spec reference:
// https://modelcontextprotocol.io/specification/2025-06-18
type StdioClient struct {
	mu sync.Mutex

	command string
	args    []string

	cmd   *exec.Cmd
	stdin io.WriteCloser
	dec   *json.Decoder
	enc   *json.Encoder

	nextID      int64
	initialized bool
}

func NewStdioClient(command string, args []string) *StdioClient {
	return &StdioClient{command: command, args: append([]string(nil), args...)}
}

func (c *StdioClient) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closeLocked()
}

func (c *StdioClient) closeLocked() error {
	var err error
	if c.stdin != nil {
		_ = c.stdin.Close()
		c.stdin = nil
	}
	if c.cmd != nil && c.cmd.Process != nil {
		// Best-effort; the process may have already exited.
		_ = c.cmd.Process.Kill()
		_ = c.cmd.Wait()
	}
	c.cmd = nil
	c.dec = nil
	c.enc = nil
	c.initialized = false
	return err
}

func (c *StdioClient) ensureStartedLocked(ctx context.Context) error {
	if c.cmd != nil {
		return nil
	}
	if c.command == "" {
		return errors.New("mcp: empty command")
	}
	path, err := exec.LookPath(c.command)
	if err != nil {
		return fmt.Errorf("mcp: %s not found in PATH: %w", c.command, err)
	}

	// Do not tie the server process lifetime to ctx; callers often use
	// per-request timeouts.
	cmd := exec.Command(path, c.args...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("mcp: stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return fmt.Errorf("mcp: stdout pipe: %w", err)
	}
	cmd.Stderr = os.Stderr

	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return fmt.Errorf("mcp: start: %w", err)
	}

	c.cmd = cmd
	c.stdin = stdin
	c.dec = json.NewDecoder(stdout)
	c.enc = json.NewEncoder(stdin)
	c.nextID = 0
	c.initialized = false
	return nil
}

type rpcError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e rpcError) Error() string {
	return fmt.Sprintf("mcp: rpc error %d: %s", e.Code, e.Message)
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      any             `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

func (c *StdioClient) callLocked(ctx context.Context, method string, params any) (json.RawMessage, error) {
	if err := c.ensureStartedLocked(ctx); err != nil {
		return nil, err
	}

	c.nextID++
	id := c.nextID
	req := map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
		"params":  params,
	}
	if err := c.enc.Encode(req); err != nil {
		_ = c.closeLocked()
		return nil, fmt.Errorf("mcp: encode request: %w", err)
	}

	for {
		resp, err := c.decodeNext(ctx)
		if err != nil {
			// If ctx was canceled, prefer its error.
			if ctxErr := ctx.Err(); ctxErr != nil {
				_ = c.closeLocked()
				return nil, ctxErr
			}
			_ = c.closeLocked()
			return nil, err
		}

		// Notifications have no id; ignore them.
		if resp.ID == nil {
			continue
		}

		// We only issue one in-flight request; ignore anything else.
		// IDs are expected to be numbers.
		idNum, ok := asInt64(resp.ID)
		if !ok || idNum != id {
			continue
		}
		if resp.Error != nil {
			return nil, resp.Error
		}
		return resp.Result, nil
	}
}

func (c *StdioClient) decodeNext(ctx context.Context) (rpcResponse, error) {
	// json.Decoder has no context support. Decode in a goroutine and interrupt by
	// killing the server process on ctx cancellation.
	type result struct {
		rpc rpcResponse
		err error
	}
	ch := make(chan result, 1)
	go func() {
		var r rpcResponse
		err := c.dec.Decode(&r)
		ch <- result{rpc: r, err: err}
	}()

	select {
	case <-ctx.Done():
		// Break any blocked decode by killing the process.
		_ = c.closeLocked()
		return rpcResponse{}, ctx.Err()
	case r := <-ch:
		if r.err != nil {
			return rpcResponse{}, fmt.Errorf("mcp: decode response: %w", r.err)
		}
		return r.rpc, nil
	}
}

func asInt64(v any) (int64, bool) {
	switch t := v.(type) {
	case float64:
		return int64(t), true
	case int64:
		return t, true
	case int:
		return int64(t), true
	case json.Number:
		i, err := t.Int64()
		return i, err == nil
	default:
		return 0, false
	}
}

func (c *StdioClient) notifyLocked(method string, params any) error {
	if c.enc == nil {
		return errors.New("mcp: not started")
	}
	msg := map[string]any{
		"jsonrpc": "2.0",
		"method":  method,
	}
	if params != nil {
		msg["params"] = params
	}
	if err := c.enc.Encode(msg); err != nil {
		_ = c.closeLocked()
		return fmt.Errorf("mcp: encode notification: %w", err)
	}
	return nil
}

func (c *StdioClient) ensureInitializedLocked(ctx context.Context) error {
	if c.initialized {
		return nil
	}
	// MCP initialize handshake.
	initParams := map[string]any{
		"protocolVersion": "2025-06-18",
		"capabilities":    map[string]any{},
		"clientInfo": map[string]any{
			"name":    "roborev",
			"version": "dev",
		},
	}
	if _, err := c.callLocked(ctx, "initialize", initParams); err != nil {
		return err
	}
	if err := c.notifyLocked("notifications/initialized", nil); err != nil {
		return err
	}
	c.initialized = true
	return nil
}

// CallTool calls a tool by name using tools/call and returns the raw tool result.
func (c *StdioClient) CallTool(ctx context.Context, toolName string, arguments map[string]any) (*ToolResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if err := c.ensureInitializedLocked(ctx); err != nil {
		return nil, err
	}
	params := map[string]any{
		"name":      toolName,
		"arguments": arguments,
	}
	raw, err := c.callLocked(ctx, "tools/call", params)
	if err != nil {
		return nil, err
	}
	var tr ToolResult
	if err := json.Unmarshal(raw, &tr); err != nil {
		return nil, fmt.Errorf("mcp: decode tool result: %w", err)
	}
	return &tr, nil
}

// ToolResult is the tools/call result shape.
type ToolResult struct {
	Content []ToolContent `json:"content"`
	IsError bool          `json:"isError,omitempty"`
}

type ToolContent struct {
	Type string `json:"type"`
	Text string `json:"text,omitempty"`
}
