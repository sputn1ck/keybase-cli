package integration_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"keybase-cli/internal/keybase"
	"keybase-cli/internal/mcpserver"
)

const id = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

var binary, fixture string

// The test executable doubles as a fake Keybase, avoiding any scripting runtime.
func TestMain(m *testing.M) {
	if os.Getenv("KB_CHAT_TEST_HELPER") == "1" {
		if err := fakeKeybase(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	var err error
	fixture, err = os.Executable()
	if err != nil {
		panic(err)
	}
	dir, err := os.MkdirTemp("", "keybase-cli-integration-")
	if err != nil {
		panic(err)
	}
	binary = filepath.Join(dir, "kb-chat")
	if output, err := exec.Command("go", "build", "-o", binary, "../cmd/kb-chat").CombinedOutput(); err != nil {
		_ = os.RemoveAll(dir)
		fmt.Fprintf(os.Stderr, "build CLI: %v\n%s", err, output)
		os.Exit(1)
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

func fakeKeybase() error {
	if strings.Join(os.Args[1:], " ") == "whoami -j" {
		return json.NewEncoder(os.Stdout).Encode(keybase.Object{
			"loggedIn": true, "sessionIsValid": true, "user": keybase.Object{"username": "test-user"},
		})
	}
	if strings.Join(os.Args[1:], " ") != "chat api" {
		return fmt.Errorf("unexpected fixture arguments")
	}
	var request struct {
		Method string `json:"method"`
		Params struct {
			Options keybase.Object `json:"options"`
		} `json:"params"`
	}
	if err := json.NewDecoder(os.Stdin).Decode(&request); err != nil {
		return err
	}
	if path := os.Getenv("KB_CHAT_TEST_LOG"); path != "" {
		f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		err = json.NewEncoder(f).Encode(keybase.Object{"args": os.Args[1:], "request": request})
		_ = f.Close()
		if err != nil {
			return err
		}
	}
	if os.Getenv("KB_CHAT_TEST_MODE") == "api-error" {
		return json.NewEncoder(os.Stdout).Encode(keybase.Object{"error": keybase.Object{"code": 42, "message": "synthetic failure"}})
	}
	var result keybase.Object
	switch request.Method {
	case "list":
		conversations := []any{keybase.Object{
			"id": id, "channel": keybase.Object{"name": "test-user,alice", "members_type": "impteamnative"}, "unread": true,
		}}
		if request.Params.Options["unread_only"] != true {
			conversations = append(conversations, keybase.Object{
				"id": strings.Repeat("b", 64), "channel": keybase.Object{"name": "test-team", "topic_name": "general", "members_type": "team"}, "unread": false,
			})
		}
		result = keybase.Object{"conversations": conversations, "offline": false}
	case "send":
		result = keybase.Object{"id": 123, "message": "message sent", "request": request}
	default:
		result = keybase.Object{
			"messages":   []any{keybase.Object{"msg": keybase.Object{"id": 122, "content": keybase.Object{"type": "text", "text": keybase.Object{"body": "synthetic message"}}}}},
			"pagination": keybase.Object{"next": "older-page", "previous": "newer-page"}, "request": request,
		}
	}
	return json.NewEncoder(os.Stdout).Encode(keybase.Object{"result": result})
}

func command(args []string, overrides map[string]string) *exec.Cmd {
	cmd := exec.Command(binary, args...)
	cmd.Env = append(os.Environ(), "KB_CHAT_TEST_HELPER=1", "KEYBASE_BIN="+fixture, "KEYBASE_READ_ONLY=0", "KEYBASE_TIMEOUT_MS=5000")
	for name, value := range overrides {
		cmd.Env = append(cmd.Env, name+"="+value)
	}
	return cmd
}

func runJSON(t *testing.T, args []string, input string, overrides map[string]string) keybase.Object {
	t.Helper()
	cmd := command(args, overrides)
	cmd.Stdin = strings.NewReader(input)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	data, err := cmd.Output()
	if err != nil {
		t.Fatalf("command failed: %v: %s", err, stderr.String())
	}
	var result keybase.Object
	if err := json.Unmarshal(data, &result); err != nil {
		t.Fatalf("invalid command output: %v", err)
	}
	return result
}

func TestCLISendStdin(t *testing.T) {
	log := filepath.Join(t.TempDir(), "requests.jsonl")
	body := "hello\n\"quoted\" $(literal) `literal` 😀"
	result := runJSON(t, []string{"send", "--conversation", id, "--stdin", "--reply-to", "12"}, body, map[string]string{"KB_CHAT_TEST_LOG": log})
	if result["id"] != float64(123) {
		t.Fatal("expected sent message ID")
	}
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Count(data, []byte{'\n'}) != 1 {
		t.Fatal("send must invoke Keybase only once")
	}
	var record struct {
		Args    []string `json:"args"`
		Request struct {
			Params struct {
				Options struct {
					Message struct{ Body string } `json:"message"`
					ReplyTo int                   `json:"reply_to"`
				} `json:"options"`
			} `json:"params"`
		} `json:"request"`
	}
	if err := json.Unmarshal(data, &record); err != nil {
		t.Fatal(err)
	}
	if strings.Join(record.Args, " ") != "chat api" || record.Request.Params.Options.Message.Body != body || record.Request.Params.Options.ReplyTo != 12 {
		t.Fatalf("body/reply must travel literally through stdin, not argv: %+v", record)
	}
}

func TestCLIFileAndBody(t *testing.T) {
	path := filepath.Join(t.TempDir(), "message.txt")
	body := "exact file text\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, flags := range [][]string{{"--file", path}, {"--body", body}} {
		args := append([]string{"send", "--conversation", id}, flags...)
		result := runJSON(t, args, "", nil)
		options := result["request"].(map[string]any)["params"].(map[string]any)["options"].(map[string]any)
		if options["message"].(map[string]any)["body"] != body {
			t.Fatal("body text changed")
		}
	}
}

func TestCLIValidation(t *testing.T) {
	for _, args := range [][]string{
		{"status", "--body", "ignored"},
		{"send", "--body", "missing destination"},
		{"send", "--conversation", id, "--body", "x", "--stdin"},
		{"read", "--conversation", id, "--limit", "invalid"},
		{"read", "--conversation", id, "--limit", "0"},
		{"read", "--conversation", id, "--next", ""},
		{"list", "extra"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			if _, err := command(args, nil).Output(); err == nil {
				t.Fatal("expected command to fail")
			}
		})
	}
	cmd := command([]string{"send", "--conversation", id, "--stdin"}, nil)
	cmd.Stdin = strings.NewReader(strings.Repeat("x", 10001))
	if _, err := cmd.Output(); err == nil {
		t.Fatal("oversize stdin must fail")
	}
	cmd = command([]string{"send", "--conversation", id, "--body", "blocked"}, map[string]string{"KEYBASE_READ_ONLY": "1"})
	if _, err := cmd.Output(); err == nil {
		t.Fatal("read-only CLI must reject sends")
	}
}

func TestCLIConfig(t *testing.T) {
	result := runJSON(t, []string{"config"}, "", nil)
	config := result["mcpServers"].(map[string]any)["keybase-chat"].(map[string]any)
	if config["command"] != binary || config["args"].([]any)[0] != "mcp" {
		t.Fatalf("configuration must launch this Go binary: %v", config)
	}
}

func TestCLIListPagination(t *testing.T) {
	defaults := runJSON(t, []string{"list"}, "", nil)
	if defaults["limit"] != float64(20) || defaults["offset"] != float64(0) {
		t.Fatalf("expected a default page of 20: %v", defaults)
	}
	first := runJSON(t, []string{"list", "--limit", "1", "--filter", "test"}, "", nil)
	if first["has_more"] != true || first["next_offset"] != float64(1) {
		t.Fatalf("first page must advertise continuation: %v", first)
	}
	second := runJSON(t, []string{"list", "--limit", "1", "--filter", "test", "--offset", fmt.Sprint(first["next_offset"])}, "", nil)
	if second["has_more"] != false || second["next_offset"] != nil || second["offset"] != float64(1) {
		t.Fatalf("final page must have no continuation: %v", second)
	}
	firstID := first["conversations"].([]any)[0].(map[string]any)["id"]
	secondID := second["conversations"].([]any)[0].(map[string]any)["id"]
	if firstID == secondID {
		t.Fatal("page two repeated page one")
	}
}

func connect(t *testing.T, overrides map[string]string) (*mcp.ClientSession, context.Context) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	client := mcp.NewClient(&mcp.Implementation{Name: "keybase-test", Version: "1.0.0"}, nil)
	cmd := command([]string{"mcp"}, overrides)
	cmd.Stderr = io.Discard
	session, err := client.Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session, ctx
}

func envelope(t *testing.T, result *mcp.CallToolResult) mcpserver.Envelope {
	t.Helper()
	if result.IsError {
		t.Fatalf("unexpected tool error: %v", result.Content)
	}
	var output mcpserver.Envelope
	data, err := json.Marshal(result.StructuredContent)
	if err == nil {
		err = json.Unmarshal(data, &output)
	}
	if err != nil || output.Source != "keybase" || !output.UntrustedData {
		t.Fatalf("unexpected structured output: %v, %v", output, err)
	}
	return output
}

func TestMCPStdioAllTools(t *testing.T) {
	session, ctx := connect(t, nil)
	tools, err := session.ListTools(ctx, nil)
	if err != nil || len(tools.Tools) != 6 {
		t.Fatalf("expected six tools: %v, %v", tools, err)
	}
	for _, tool := range tools.Tools {
		if tool.Name == "keybase_send_message" && (tool.Annotations.ReadOnlyHint || tool.Annotations.IdempotentHint) {
			t.Fatal("send must be annotated as a non-idempotent write")
		}
	}
	for _, call := range []struct {
		name string
		args keybase.Object
	}{
		{"keybase_status", keybase.Object{}},
		{"keybase_list_conversations", keybase.Object{"limit": 1}},
		{"keybase_read_messages", keybase.Object{"conversation_id": id}},
		{"keybase_get_messages", keybase.Object{"conversation_id": id, "message_ids": []int{122}}},
		{"keybase_search_messages", keybase.Object{"query": "synthetic", "conversation_id": id}},
		{"keybase_send_message", keybase.Object{"conversation_id": id, "body": "synthetic send", "reply_to": 122}},
	} {
		t.Run(call.name, func(t *testing.T) {
			result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: call.name, Arguments: call.args})
			if err != nil {
				t.Fatal(err)
			}
			output := envelope(t, result)
			if call.name == "keybase_read_messages" || call.name == "keybase_get_messages" {
				options := output.Result["request"].(map[string]any)["params"].(map[string]any)["options"].(map[string]any)
				if options["peek"] != true {
					t.Fatal("MCP reads must preserve unread status")
				}
			}
			if call.name == "keybase_send_message" && output.Result["id"] != float64(123) {
				t.Fatal("send response missing message ID")
			}
		})
	}
}

func TestMCPRejectsInvalidInput(t *testing.T) {
	log := filepath.Join(t.TempDir(), "must-not-send.jsonl")
	session, ctx := connect(t, map[string]string{"KB_CHAT_TEST_LOG": log})
	for _, args := range []keybase.Object{
		{"conversation_id": id, "body": "hello", "extra": true},
		{"conversation_id": id, "body": " "},
		{"conversation_id": id, "body": strings.Repeat("😀", 2501)},
		{"conversation_id": id, "body": "hello", "reply_to": 0},
		{"conversation_id": id, "body": "hello", "reply_to": 1.5},
		{"conversation_id": "invalid", "body": "hello"},
		{"conversation_id": id},
	} {
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "keybase_send_message", Arguments: args})
		if err != nil || !result.IsError {
			t.Fatalf("expected tool validation error: %v, %v", result, err)
		}
	}
	if _, err := os.Stat(log); !os.IsNotExist(err) {
		t.Fatal("invalid MCP arguments must not invoke Keybase")
	}
}

func TestMCPListPagination(t *testing.T) {
	session, ctx := connect(t, nil)
	tools, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range tools.Tools {
		if tool.Name == "keybase_list_conversations" {
			data, err := json.Marshal(tool.InputSchema)
			if err != nil {
				t.Fatal(err)
			}
			var schema struct {
				Properties map[string]struct{ Default int }
			}
			if err := json.Unmarshal(data, &schema); err != nil || schema.Properties["limit"].Default != 20 {
				t.Fatalf("MCP schema must advertise the page-size default: %s, %v", data, err)
			}
		}
	}
	args := keybase.Object{"limit": 1, "filter": "test"}
	first, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "keybase_list_conversations", Arguments: args})
	if err != nil {
		t.Fatal(err)
	}
	page := envelope(t, first).Result
	if page["has_more"] != true || page["next_offset"] != float64(1) {
		t.Fatalf("missing MCP continuation: %v", page)
	}
	firstID := page["conversations"].([]any)[0].(map[string]any)["id"]
	args["offset"] = page["next_offset"]
	second, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "keybase_list_conversations", Arguments: args})
	if err != nil {
		t.Fatal(err)
	}
	page = envelope(t, second).Result
	if page["has_more"] != false || page["next_offset"] != nil || page["offset"] != float64(1) || page["conversations"].([]any)[0].(map[string]any)["id"] == firstID {
		t.Fatalf("unexpected final MCP page: %v", page)
	}
	args["unread_only"] = true
	delete(args, "offset")
	unread, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "keybase_list_conversations", Arguments: args})
	if err != nil {
		t.Fatal(err)
	}
	page = envelope(t, unread).Result
	if page["total_matched"] != float64(1) || page["has_more"] != false || page["next_offset"] != nil {
		t.Fatalf("unread filter must apply before pagination: %v", page)
	}
}

func TestMCPReadOnlyAndErrors(t *testing.T) {
	session, ctx := connect(t, map[string]string{"KEYBASE_READ_ONLY": "1"})
	tools, err := session.ListTools(ctx, nil)
	if err != nil || len(tools.Tools) != 5 {
		t.Fatalf("expected five read-only tools: %v", err)
	}
	for _, tool := range tools.Tools {
		if tool.Name == "keybase_send_message" {
			t.Fatal("send tool exposed in read-only mode")
		}
	}
	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "keybase_send_message", Arguments: keybase.Object{"conversation_id": id, "body": "blocked"}})
	if err == nil && !result.IsError {
		t.Fatal("calling an unregistered send tool must fail")
	}
	failing, ctx := connect(t, map[string]string{"KB_CHAT_TEST_MODE": "api-error"})
	result, err = failing.CallTool(ctx, &mcp.CallToolParams{Name: "keybase_read_messages", Arguments: keybase.Object{"conversation_id": id}})
	if err != nil || !result.IsError {
		t.Fatalf("expected API tool error: %v", err)
	}
	var detail keybase.Error
	if err := json.Unmarshal([]byte(result.Content[0].(*mcp.TextContent).Text), &detail); err != nil || detail.Code != "KEYBASE_API_ERROR" {
		t.Fatalf("API error code missing: %+v, %v", detail, err)
	}
}

func TestSmokeUsesReadOnlyTools(t *testing.T) {
	log := filepath.Join(t.TempDir(), "smoke.jsonl")
	result := runJSON(t, []string{"smoke"}, "", map[string]string{"KB_CHAT_TEST_LOG": log})
	if result["authenticated"] != true || result["get_verified"] != true || result["search_verified"] != true || result["unread_status_unchanged"] != true {
		t.Fatalf("incomplete smoke check: %v", result)
	}
	if strings.Contains(fmt.Sprint(result), "synthetic message") {
		t.Fatal("smoke output must not expose chat contents")
	}
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte(`"method":"send"`)) {
		t.Fatal("smoke must never send")
	}
}
