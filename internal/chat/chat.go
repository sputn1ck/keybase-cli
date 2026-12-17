// Package chat provides the shared behavior and validation for the CLI and MCP tools.
package chat

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"keybase-cli/internal/keybase"
)

const (
	MaxBodyBytes     = 10000
	DefaultListLimit = 20
)

type StatusArgs struct{}

type ListArgs struct {
	UnreadOnly bool   `json:"unread_only,omitempty" jsonschema:"Only conversations with unread messages."`
	Filter     string `json:"filter,omitempty" jsonschema:"Case-insensitive substring of the name, channel, or ID; at most 200 characters."`
	Limit      *int   `json:"limit,omitempty" jsonschema:"Page size from 1 to 500; default 20."`
	Offset     int    `json:"offset,omitempty" jsonschema:"Offset from 0 to 100000; use next_offset from the last list."`
}

type ReadArgs struct {
	ConversationID string  `json:"conversation_id" jsonschema:"Exact 64-character conversation ID from list."`
	Limit          *int    `json:"limit,omitempty" jsonschema:"Page size from 1 to 100; default 30."`
	Next           *string `json:"next,omitempty" jsonschema:"Opaque pagination.next cursor for older messages; omit previous."`
	Previous       *string `json:"previous,omitempty" jsonschema:"Opaque pagination.previous cursor for newer messages; omit next."`
	UnreadOnly     bool    `json:"unread_only,omitempty"`
}

type GetArgs struct {
	ConversationID string `json:"conversation_id" jsonschema:"Exact 64-character conversation ID from list."`
	MessageIDs     []int  `json:"message_ids" jsonschema:"From 1 to 100 positive message IDs."`
}

type SearchArgs struct {
	Query          string  `json:"query" jsonschema:"Keybase search query, from 1 to 1000 characters."`
	ConversationID *string `json:"conversation_id,omitempty" jsonschema:"Exact conversation ID; omit to search the whole inbox."`
	MaxHits        *int    `json:"max_hits,omitempty" jsonschema:"Maximum hits from 1 to 100; default 20."`
	SentBy         *string `json:"sent_by,omitempty" jsonschema:"Optional sender username."`
}

type SendArgs struct {
	ConversationID string `json:"conversation_id" jsonschema:"Exact 64-character destination ID from list; verify its participants or team/channel."`
	Body           string `json:"body" jsonschema:"Nonblank message text, at most 10000 UTF-8 bytes."`
	ReplyTo        *int   `json:"reply_to,omitempty" jsonschema:"Positive ID of a message in this conversation to reply to."`
}

type Service struct{ Client *keybase.Client }

func (s *Service) Status(ctx context.Context, _ StatusArgs) (keybase.Object, error) {
	result, err := s.Client.Status(ctx)
	if err == nil {
		result["read_only"] = s.Client.ReadOnly
	}
	return result, err
}

func (s *Service) List(ctx context.Context, args ListArgs) (keybase.Object, error) {
	limit, err := bounded(args.Limit, DefaultListLimit, 1, 500, "limit")
	if err != nil {
		return nil, err
	}
	if args.Offset < 0 || args.Offset > 100000 || utf8.RuneCountInString(args.Filter) > 200 {
		return nil, errors.New("offset must be between 0 and 100000; filter must be at most 200 characters")
	}
	result, err := s.Client.API(ctx, "list", keybase.Object{"unread_only": args.UnreadOnly, "fail_offline": true})
	if err != nil {
		return nil, err
	}
	conversations, ok := result["conversations"].([]any)
	if !ok {
		return nil, &keybase.Error{Code: "KEYBASE_RESPONSE_INVALID", Message: "Keybase did not return a conversations array."}
	}
	filtered := make([]any, 0, len(conversations))
	filter := strings.ToLower(args.Filter)
	for _, raw := range conversations {
		c, _ := raw.(map[string]any)
		channel, _ := c["channel"].(map[string]any)
		match := filter == ""
		for _, value := range []any{c["id"], channel["name"], channel["topic_name"]} {
			if text, ok := value.(string); ok && strings.Contains(strings.ToLower(text), filter) {
				match = true
			}
		}
		if match {
			filtered = append(filtered, raw)
		}
	}
	start := min(args.Offset, len(filtered))
	end := min(start+limit, len(filtered))
	var next any
	if end < len(filtered) {
		next = end
	}
	offline, _ := result["offline"].(bool)
	return keybase.Object{
		"conversations": filtered[start:end], "total_matched": len(filtered), "offline": offline,
		"limit": limit, "offset": args.Offset, "has_more": next != nil, "next_offset": next,
	}, nil
}

func (s *Service) Read(ctx context.Context, args ReadArgs) (keybase.Object, error) {
	if err := validateConversation(args.ConversationID); err != nil {
		return nil, err
	}
	limit, err := bounded(args.Limit, 30, 1, 100, "limit")
	if err != nil {
		return nil, err
	}
	if args.Next != nil && args.Previous != nil {
		return nil, errors.New("specify next or previous, not both")
	}
	pagination := keybase.Object{"num": limit}
	for name, cursor := range map[string]*string{"next": args.Next, "previous": args.Previous} {
		if cursor != nil {
			if len(*cursor) == 0 || len(*cursor) > 4096 {
				return nil, errors.New("pagination cursors must contain 1 to 4096 bytes")
			}
			pagination[name] = *cursor
		}
	}
	return s.Client.API(ctx, "read", keybase.Object{
		"conversation_id": args.ConversationID, "peek": true, "fail_offline": true,
		"unread_only": args.UnreadOnly, "pagination": pagination,
	})
}

func (s *Service) Get(ctx context.Context, args GetArgs) (keybase.Object, error) {
	if err := validateConversation(args.ConversationID); err != nil {
		return nil, err
	}
	if len(args.MessageIDs) < 1 || len(args.MessageIDs) > 100 {
		return nil, errors.New("message_ids must contain 1 to 100 IDs")
	}
	for _, id := range args.MessageIDs {
		if !validMessageID(id) {
			return nil, errors.New("message IDs must be integers between 1 and 2147483647")
		}
	}
	return s.Client.API(ctx, "get", keybase.Object{
		"conversation_id": args.ConversationID, "message_ids": args.MessageIDs, "peek": true, "fail_offline": true,
	})
}

func (s *Service) Search(ctx context.Context, args SearchArgs) (keybase.Object, error) {
	length := utf8.RuneCountInString(args.Query)
	if length < 1 || length > 1000 {
		return nil, errors.New("query must contain 1 to 1000 characters")
	}
	hits, err := bounded(args.MaxHits, 20, 1, 100, "max_hits")
	if err != nil {
		return nil, err
	}
	options := keybase.Object{"query": args.Query, "max_hits": hits, "before_context": 0, "after_context": 0}
	if args.ConversationID != nil {
		if err := validateConversation(*args.ConversationID); err != nil {
			return nil, err
		}
		options["conversation_id"] = *args.ConversationID
	}
	if args.SentBy != nil {
		if n := utf8.RuneCountInString(*args.SentBy); n < 1 || n > 100 {
			return nil, errors.New("sent_by must contain 1 to 100 characters")
		}
		options["sent_by"] = *args.SentBy
	}
	return s.Client.API(ctx, "searchinbox", options)
}

func (s *Service) Send(ctx context.Context, args SendArgs) (keybase.Object, error) {
	if err := validateConversation(args.ConversationID); err != nil {
		return nil, err
	}
	if strings.TrimSpace(args.Body) == "" || !utf8.ValidString(args.Body) || len(args.Body) > MaxBodyBytes {
		return nil, errors.New("body must be nonblank valid UTF-8 text of at most 10000 bytes")
	}
	options := keybase.Object{
		"conversation_id": args.ConversationID, "message": keybase.Object{"body": args.Body}, "nonblock": false,
	}
	if args.ReplyTo != nil {
		if !validMessageID(*args.ReplyTo) {
			return nil, errors.New("reply_to must be an integer between 1 and 2147483647")
		}
		options["reply_to"] = *args.ReplyTo
	}
	// Blocking send returns a message ID. Never retry automatically.
	return s.Client.API(ctx, "send", options)
}

var conversationPattern = regexp.MustCompile(`^[0-9a-fA-F]{64}$`)

func validateConversation(id string) error {
	if !conversationPattern.MatchString(id) {
		return errors.New("use a 64-character conversation ID from list")
	}
	return nil
}

func validMessageID(id int) bool { return id > 0 && id <= 2147483647 }

func bounded(value *int, fallback, low, high int, name string) (int, error) {
	if value == nil {
		return fallback, nil
	}
	if *value < low || *value > high {
		return 0, fmt.Errorf("%s must be between %d and %d", name, low, high)
	}
	return *value, nil
}
