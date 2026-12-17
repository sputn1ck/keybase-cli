package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"keybase-cli/internal/keybase"
	"keybase-cli/internal/mcpserver"
)

// smoke exercises the real binary over stdio, with sending forcibly disabled.
func smoke(ctx context.Context, out io.Writer) error {
	binary, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, binary, "mcp")
	cmd.Env = append(os.Environ(), "KEYBASE_READ_ONLY=1")
	cmd.Stderr = io.Discard
	client := mcp.NewClient(&mcp.Implementation{Name: "keybase-live-smoke", Version: mcpserver.Version}, nil)
	session, err := client.Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
	if err != nil {
		return err
	}
	defer session.Close()
	tools, err := session.ListTools(ctx, nil)
	if err != nil {
		return err
	}
	if len(tools.Tools) != 5 {
		return errors.New("expected five read-only tools")
	}
	for _, tool := range tools.Tools {
		if !tool.Annotations.ReadOnlyHint {
			return errors.New("smoke server unexpectedly exposed a write tool")
		}
	}
	call := func(name string, args keybase.Object) (keybase.Object, error) {
		response, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			return nil, err
		}
		if response.IsError {
			return nil, fmt.Errorf("%s failed; check your Keybase desktop login", name)
		}
		var envelope mcpserver.Envelope
		data, err := json.Marshal(response.StructuredContent)
		if err == nil {
			err = json.Unmarshal(data, &envelope)
		}
		if err != nil || envelope.Result == nil {
			return nil, errors.New("MCP server returned invalid structured content")
		}
		return envelope.Result, nil
	}
	status, err := call("keybase_status", keybase.Object{})
	if err != nil {
		return err
	}
	if status["loggedIn"] != true || status["sessionIsValid"] != true {
		return errors.New("Keybase desktop is not signed in with a valid session")
	}
	inbox, err := call("keybase_list_conversations", keybase.Object{"limit": 1})
	if err != nil {
		return err
	}
	summary := keybase.Object{"authenticated": true, "read_tools": len(tools.Tools), "conversations": inbox["total_matched"]}
	conversations, ok := inbox["conversations"].([]any)
	if !ok {
		return errors.New("missing conversations in MCP response")
	}
	if len(conversations) == 0 {
		return writeJSON(out, summary)
	}
	conversation, ok := conversations[0].(map[string]any)
	if !ok {
		return errors.New("invalid conversation in MCP response")
	}
	id, ok := conversation["id"].(string)
	if !ok {
		return errors.New("missing conversation ID")
	}
	page, err := call("keybase_read_messages", keybase.Object{"conversation_id": id, "limit": 1})
	if err != nil {
		return err
	}
	messages, ok := page["messages"].([]any)
	if !ok {
		return errors.New("missing messages in MCP response")
	}
	summary["messages_read"] = len(messages)
	for _, raw := range messages {
		item, _ := raw.(map[string]any)
		message, _ := item["msg"].(map[string]any)
		if messageID, ok := message["id"].(float64); ok {
			if _, err := call("keybase_get_messages", keybase.Object{"conversation_id": id, "message_ids": []int{int(messageID)}}); err != nil {
				return err
			}
			summary["get_verified"] = true
			break
		}
	}
	if _, err := call("keybase_search_messages", keybase.Object{
		"conversation_id": id, "query": "keybase-chat-smoke-no-match", "max_hits": 1,
	}); err != nil {
		return err
	}
	summary["search_verified"] = true
	after, err := call("keybase_list_conversations", keybase.Object{"filter": id, "limit": 1})
	if err != nil {
		return err
	}
	afterConversations, _ := after["conversations"].([]any)
	if len(afterConversations) > 0 {
		current, _ := afterConversations[0].(map[string]any)
		summary["unread_status_unchanged"] = current["unread"] == conversation["unread"]
	} else {
		summary["unread_status_unchanged"] = false
	}
	return writeJSON(out, summary)
}
