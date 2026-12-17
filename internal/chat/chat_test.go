package chat

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"keybase-cli/internal/keybase"
)

const testID = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

type request struct {
	Method string `json:"method"`
	Params struct {
		Options keybase.Object `json:"options"`
	} `json:"params"`
}

func stub(result keybase.Object) (*Service, *[]request) {
	var calls []request
	client := &keybase.Client{Run: func(_ context.Context, args []string, input []byte) ([]byte, error) {
		if len(args) != 2 || args[0] != "chat" || args[1] != "api" {
			panic("message contents must not be passed as arguments")
		}
		var call request
		if err := json.Unmarshal(input, &call); err != nil {
			panic(err)
		}
		calls = append(calls, call)
		return json.Marshal(keybase.Object{"result": result})
	}}
	return &Service{Client: client}, &calls
}

func ptr[T any](value T) *T { return &value }

func TestReadAndGetPeek(t *testing.T) {
	s, calls := stub(keybase.Object{})
	ctx := context.Background()
	if _, err := s.Read(ctx, ReadArgs{ConversationID: testID, Limit: ptr(5), Next: ptr("opaque+/=")}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(ctx, GetArgs{ConversationID: testID, MessageIDs: []int{12, 14}}); err != nil {
		t.Fatal(err)
	}
	for _, call := range *calls {
		if call.Params.Options["peek"] != true || call.Params.Options["fail_offline"] != true {
			t.Fatal("reads must preserve unread status and fail offline")
		}
	}
	pagination := (*calls)[0].Params.Options["pagination"].(map[string]any)
	if pagination["next"] != "opaque+/=" || pagination["num"] != float64(5) {
		t.Fatalf("unexpected pagination: %v", pagination)
	}
}

func TestListPagination(t *testing.T) {
	s, calls := stub(keybase.Object{"conversations": []any{
		keybase.Object{"id": testID, "channel": keybase.Object{"name": "alpha", "topic_name": "General"}},
		keybase.Object{"id": strings.Repeat("b", 64), "channel": keybase.Object{"name": "beta", "topic_name": "general"}},
		keybase.Object{"id": strings.Repeat("c", 64), "channel": keybase.Object{"name": "gamma", "topic_name": "random"}},
	}})
	first, err := s.List(context.Background(), ListArgs{Filter: "GENERAL", Limit: ptr(1), UnreadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	if first["total_matched"] != 2 || first["next_offset"] != 1 || first["has_more"] != true || first["limit"] != 1 || first["offset"] != 0 || (*calls)[0].Params.Options["unread_only"] != true {
		t.Fatalf("unexpected filtered page: %v", first)
	}
	second, err := s.List(context.Background(), ListArgs{Filter: "general", Limit: ptr(1), Offset: first["next_offset"].(int)})
	if err != nil {
		t.Fatal(err)
	}
	if second["next_offset"] != nil || second["has_more"] != false || second["offset"] != 1 || second["conversations"].([]any)[0].(map[string]any)["id"] != strings.Repeat("b", 64) {
		t.Fatalf("unexpected second page: %v", second)
	}
	empty, err := s.List(context.Background(), ListArgs{Offset: 999})
	if err != nil || len(empty["conversations"].([]any)) != 0 || empty["has_more"] != false || empty["next_offset"] != nil || empty["offset"] != 999 {
		t.Fatalf("offset beyond the end should return an empty page: %v, %v", empty, err)
	}
}

func TestListWalkDefaultPages(t *testing.T) {
	conversations := make([]any, 45)
	for i := range conversations {
		conversations[i] = keybase.Object{"id": fmt.Sprintf("%064x", i), "channel": keybase.Object{"name": "test"}}
	}
	s, _ := stub(keybase.Object{"conversations": conversations})
	seen := make(map[string]bool)
	args := ListArgs{}
	pages := 0
	for {
		page, err := s.List(context.Background(), args)
		if err != nil {
			t.Fatal(err)
		}
		pages++
		rows := page["conversations"].([]any)
		if page["limit"] != 20 || page["offset"] != args.Offset || page["total_matched"] != 45 || len(rows) > 20 {
			t.Fatalf("unexpected page metadata: %v", page)
		}
		for _, raw := range rows {
			id := raw.(map[string]any)["id"].(string)
			if seen[id] {
				t.Fatalf("duplicate conversation across pages: %s", id)
			}
			seen[id] = true
		}
		if page["has_more"] == false {
			if page["next_offset"] != nil || len(rows) != 5 {
				t.Fatal("final page must have five conversations and no continuation")
			}
			break
		}
		next, ok := page["next_offset"].(int)
		if !ok || next <= args.Offset {
			t.Fatal("next_offset must advance")
		}
		args.Offset = next
	}
	if len(seen) != 45 || pages != 3 {
		t.Fatalf("pagination missed conversations: %d conversations in %d pages", len(seen), pages)
	}
}

func TestListEmptyAndExactPageBoundary(t *testing.T) {
	for _, count := range []int{0, 20} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			conversations := make([]any, count)
			for i := range conversations {
				conversations[i] = keybase.Object{"id": fmt.Sprintf("%064x", i)}
			}
			s, _ := stub(keybase.Object{"conversations": conversations})
			page, err := s.List(context.Background(), ListArgs{})
			if err != nil {
				t.Fatal(err)
			}
			if len(page["conversations"].([]any)) != count || page["has_more"] != false || page["next_offset"] != nil {
				t.Fatalf("unexpected continuation at page boundary: %v", page)
			}
		})
	}
}

func TestValidateBeforeKeybase(t *testing.T) {
	s, calls := stub(keybase.Object{})
	ctx := context.Background()
	tests := map[string]func() error{
		"ambiguous pagination": func() error {
			_, err := s.Read(ctx, ReadArgs{ConversationID: testID, Next: ptr("a"), Previous: ptr("b")})
			return err
		},
		"empty cursor":        func() error { _, err := s.Read(ctx, ReadArgs{ConversationID: testID, Next: ptr("")}); return err },
		"zero limit":          func() error { _, err := s.Read(ctx, ReadArgs{ConversationID: testID, Limit: ptr(0)}); return err },
		"invalid destination": func() error { _, err := s.Send(ctx, SendArgs{ConversationID: "--help", Body: "hi"}); return err },
		"blank message":       func() error { _, err := s.Send(ctx, SendArgs{ConversationID: testID, Body: "  "}); return err },
		"oversize UTF-8 body": func() error {
			_, err := s.Send(ctx, SendArgs{ConversationID: testID, Body: strings.Repeat("😀", 2501)})
			return err
		},
		"invalid UTF-8": func() error {
			_, err := s.Send(ctx, SendArgs{ConversationID: testID, Body: string([]byte{0xff})})
			return err
		},
		"invalid reply": func() error {
			_, err := s.Send(ctx, SendArgs{ConversationID: testID, Body: "hi", ReplyTo: ptr(0)})
			return err
		},
		"empty get":                    func() error { _, err := s.Get(ctx, GetArgs{ConversationID: testID}); return err },
		"invalid get ID":               func() error { _, err := s.Get(ctx, GetArgs{ConversationID: testID, MessageIDs: []int{-1}}); return err },
		"invalid optional destination": func() error { _, err := s.Search(ctx, SearchArgs{Query: "hi", ConversationID: ptr("")}); return err },
		"missing query":                func() error { _, err := s.Search(ctx, SearchArgs{}); return err },
		"large list limit":             func() error { _, err := s.List(ctx, ListArgs{Limit: ptr(501)}); return err },
	}
	for name, check := range tests {
		t.Run(name, func(t *testing.T) {
			if err := check(); err == nil {
				t.Fatal("expected validation failure")
			}
		})
	}
	if len(*calls) != 0 {
		t.Fatal("invalid input must never invoke Keybase")
	}
}

func TestSendExactBodyAndReply(t *testing.T) {
	s, calls := stub(keybase.Object{"id": 123})
	body := "hello \"quoted\"\n$(do not execute) `literal` 😀"
	result, err := s.Send(context.Background(), SendArgs{ConversationID: testID, Body: body, ReplyTo: ptr(12)})
	if err != nil {
		t.Fatal(err)
	}
	options := (*calls)[0].Params.Options
	if result["id"] != float64(123) || options["reply_to"] != float64(12) || options["nonblock"] != false || options["message"].(map[string]any)["body"] != body {
		t.Fatalf("send must preserve exact text and reply target: %v", options)
	}
}

func TestSearchOptions(t *testing.T) {
	s, calls := stub(keybase.Object{})
	if _, err := s.Search(context.Background(), SearchArgs{Query: "hello", ConversationID: ptr(testID), SentBy: ptr("alice")}); err != nil {
		t.Fatal(err)
	}
	call := (*calls)[0]
	if call.Method != "searchinbox" || call.Params.Options["max_hits"] != float64(20) || call.Params.Options["sent_by"] != "alice" {
		t.Fatalf("unexpected search options: %v", call)
	}
}
