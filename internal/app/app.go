// Package app implements the kb-chat command line.
package app

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"keybase-cli/internal/chat"
	"keybase-cli/internal/keybase"
	"keybase-cli/internal/mcpserver"
)

const Help = `kb-chat — Keybase chat using your desktop login

Usage:
  kb-chat status
  kb-chat list [--filter NAME] [--unread] [--limit 20] [--offset 0]
  kb-chat read --conversation ID [--limit 30] [--next CURSOR | --previous CURSOR] [--unread]
  kb-chat get --conversation ID --ids 123,124
  kb-chat search --query TEXT [--conversation ID] [--limit 20] [--sent-by USER]
  kb-chat send --conversation ID (--body TEXT | --stdin | --file PATH) [--reply-to ID]
  kb-chat mcp
  kb-chat config
  kb-chat smoke

All command results are JSON. Reads preserve unread status.
List returns 20 conversations by default; pass next_offset as --offset for the next page.
Sending acts as your logged-in user; sends are never automatically retried.
smoke checks the live MCP server in read-only mode and logs no message contents.
Environment: KEYBASE_BIN, KEYBASE_TIMEOUT_MS (60000), KEYBASE_READ_ONLY (0 or 1).
`

// Run uses injectable streams so the CLI and stdio server can be tested together.
func Run(ctx context.Context, args []string, in io.Reader, out io.Writer) error {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
		_, err := io.WriteString(out, Help)
		return err
	}
	command := args[0]
	fs := flag.NewFlagSet(command, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var conversation, filter, next, previous, ids, query, sentBy, body, file string
	var limit, offset, replyTo int
	var unread, stdin bool
	conv := func() { fs.StringVar(&conversation, "conversation", "", "conversation ID") }
	lim := func() { fs.IntVar(&limit, "limit", 0, "result limit") }
	uread := func() { fs.BoolVar(&unread, "unread", false, "unread only") }
	switch command {
	case "status", "mcp", "config", "smoke":
	case "list":
		fs.StringVar(&filter, "filter", "", "conversation filter")
		fs.IntVar(&offset, "offset", 0, "list offset")
		lim()
		uread()
	case "read":
		conv()
		lim()
		uread()
		fs.StringVar(&next, "next", "", "older messages cursor")
		fs.StringVar(&previous, "previous", "", "newer messages cursor")
	case "get":
		conv()
		fs.StringVar(&ids, "ids", "", "comma-separated message IDs")
	case "search":
		conv()
		lim()
		fs.StringVar(&query, "query", "", "search query")
		fs.StringVar(&sentBy, "sent-by", "", "sender username")
	case "send":
		conv()
		fs.StringVar(&body, "body", "", "message text")
		fs.StringVar(&file, "file", "", "message file")
		fs.BoolVar(&stdin, "stdin", false, "read message from stdin")
		fs.IntVar(&replyTo, "reply-to", 0, "reply target message ID")
	default:
		return errors.New("unknown command; run kb-chat --help")
	}
	if err := fs.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			_, err = io.WriteString(out, Help)
			return err
		}
		return err
	}
	if fs.NArg() > 0 {
		return errors.New("unexpected positional arguments; run kb-chat --help")
	}
	present := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) { present[f.Name] = true })
	optionalInt := func(name string, value int) *int {
		if present[name] {
			return &value
		}
		return nil
	}
	optionalString := func(name, value string) *string {
		if present[name] {
			return &value
		}
		return nil
	}
	if command == "config" {
		binary, err := os.Executable()
		if err != nil {
			return err
		}
		binary, err = filepath.Abs(binary)
		if err != nil {
			return err
		}
		return writeJSON(out, keybase.Object{"mcpServers": keybase.Object{"keybase-chat": keybase.Object{
			"command": binary, "args": []string{"mcp"},
		}}})
	}
	config, err := keybase.LoadConfig(os.Getenv)
	if err != nil {
		return err
	}
	if command == "smoke" {
		return smoke(ctx, out)
	}
	service := &chat.Service{Client: &keybase.Client{Run: keybase.NewRunner(config), ReadOnly: config.ReadOnly}}
	if command == "mcp" {
		return mcpserver.New(service).Run(ctx, &mcp.IOTransport{Reader: io.NopCloser(in), Writer: nopWriteCloser{out}})
	}
	var result keybase.Object
	switch command {
	case "status":
		result, err = service.Status(ctx, chat.StatusArgs{})
	case "list":
		result, err = service.List(ctx, chat.ListArgs{Filter: filter, Offset: offset, Limit: optionalInt("limit", limit), UnreadOnly: unread})
	case "read":
		result, err = service.Read(ctx, chat.ReadArgs{
			ConversationID: conversation, Limit: optionalInt("limit", limit), UnreadOnly: unread,
			Next: optionalString("next", next), Previous: optionalString("previous", previous),
		})
	case "get":
		var messageIDs []int
		for _, value := range strings.Split(ids, ",") {
			id, parseErr := strconv.Atoi(value)
			if parseErr != nil {
				return errors.New("--ids must contain comma-separated integers")
			}
			messageIDs = append(messageIDs, id)
		}
		result, err = service.Get(ctx, chat.GetArgs{ConversationID: conversation, MessageIDs: messageIDs})
	case "search":
		result, err = service.Search(ctx, chat.SearchArgs{
			Query: query, ConversationID: optionalString("conversation", conversation),
			MaxHits: optionalInt("limit", limit), SentBy: optionalString("sent-by", sentBy),
		})
	case "send":
		sources := 0
		for _, used := range []bool{present["body"], stdin, present["file"]} {
			if used {
				sources++
			}
		}
		if sources != 1 {
			return errors.New("provide exactly one of --body, --stdin, or --file")
		}
		if config.ReadOnly {
			return &keybase.Error{Code: "READ_ONLY", Message: "Sending is disabled by KEYBASE_READ_ONLY=1."}
		}
		if stdin {
			body, err = readBody(in)
		} else if present["file"] {
			var f *os.File
			f, err = os.Open(file)
			if err == nil {
				body, err = readBody(f)
				_ = f.Close()
			}
		}
		if err != nil {
			return err
		}
		result, err = service.Send(ctx, chat.SendArgs{ConversationID: conversation, Body: body, ReplyTo: optionalInt("reply-to", replyTo)})
	}
	if err != nil {
		return err
	}
	return writeJSON(out, result)
}

func readBody(r io.Reader) (string, error) {
	data, err := io.ReadAll(io.LimitReader(r, chat.MaxBodyBytes+1))
	if err != nil {
		return "", err
	}
	if len(data) > chat.MaxBodyBytes {
		return "", fmt.Errorf("message body must be at most %d UTF-8 bytes", chat.MaxBodyBytes)
	}
	return string(data), nil
}

func writeJSON(w io.Writer, value any) error {
	encoder := json.NewEncoder(w)
	encoder.SetIndent("", "  ")
	encoder.SetEscapeHTML(false)
	return encoder.Encode(value)
}

type nopWriteCloser struct{ io.Writer }

func (nopWriteCloser) Close() error { return nil }
