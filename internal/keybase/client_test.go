package keybase

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

func TestConfig(t *testing.T) {
	for _, env := range []map[string]string{
		{"KEYBASE_READ_ONLY": "true"}, {"KEYBASE_TIMEOUT_MS": "NaN"}, {"KEYBASE_TIMEOUT_MS": "0"},
	} {
		if _, err := LoadConfig(func(key string) string { return env[key] }); err == nil {
			t.Fatalf("expected error for %v", env)
		}
	}
	c, err := LoadConfig(func(key string) string {
		return map[string]string{"KEYBASE_BIN": "/custom/keybase", "KEYBASE_READ_ONLY": "1", "KEYBASE_TIMEOUT_MS": "2000"}[key]
	})
	if err != nil || c.Binary != "/custom/keybase" || !c.ReadOnly || c.Timeout != 2*time.Second {
		t.Fatalf("unexpected config: %+v, %v", c, err)
	}
}

func TestAPIErrorWithSuccessfulProcess(t *testing.T) {
	c := &Client{Run: func(context.Context, []string, []byte) ([]byte, error) {
		return []byte(`{"error":{"code":42,"message":"not logged in"}}`), nil
	}}
	_, err := c.API(context.Background(), "read", Object{})
	if err == nil || ErrorInfo(err).Code != "KEYBASE_API_ERROR" || err.Error() != "not logged in" {
		t.Fatalf("expected API error, got %v", err)
	}
}

func TestUncertainSendNeverRetries(t *testing.T) {
	for _, response := range []string{"invalid json", `{}`, `{"result":{}}`, "throw"} {
		t.Run(response, func(t *testing.T) {
			calls := 0
			c := &Client{Run: func(context.Context, []string, []byte) ([]byte, error) {
				calls++
				if response == "throw" {
					return nil, errors.New("timeout")
				}
				return []byte(response), nil
			}}
			_, err := c.API(context.Background(), "send", Object{})
			if err == nil || ErrorInfo(err).Code != "SEND_OUTCOME_UNKNOWN" || calls != 1 {
				t.Fatalf("expected one uncertain send, got %d calls and %v", calls, err)
			}
		})
	}
}

func TestReadOnlyBlocksBackend(t *testing.T) {
	calls := 0
	c := &Client{ReadOnly: true, Run: func(context.Context, []string, []byte) ([]byte, error) { calls++; return nil, nil }}
	_, err := c.API(context.Background(), "send", Object{})
	if err == nil || ErrorInfo(err).Code != "READ_ONLY" || calls != 0 {
		t.Fatalf("read-only send should fail without invoking Keybase: %v", err)
	}
}

func TestRunnerFailures(t *testing.T) {
	_, err := NewRunner(Config{Binary: t.TempDir() + "/missing", Timeout: time.Second})(context.Background(), nil, nil)
	if err == nil || ErrorInfo(err).Code != "KEYBASE_NOT_FOUND" {
		t.Fatalf("expected missing binary, got %v", err)
	}
	t.Setenv("KB_CHAT_RUNNER_HELPER", "1")
	runner := NewRunner(Config{Binary: os.Args[0], Timeout: 100 * time.Millisecond})
	_, err = runner(context.Background(), []string{"-test.run=TestRunnerHelper"}, nil)
	if err == nil || ErrorInfo(err).Code != "KEYBASE_INTERRUPTED" || strings.Contains(err.Error(), "private-output") {
		t.Fatalf("expected sanitized timeout, got %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = runner(ctx, nil, nil)
	if err == nil || ErrorInfo(err).Code != "KEYBASE_INTERRUPTED" {
		t.Fatalf("expected cancellation, got %v", err)
	}
}

func TestRunnerHelper(t *testing.T) {
	mode := os.Getenv("KB_CHAT_RUNNER_HELPER")
	if mode == "oversize" {
		_, _ = os.Stdout.Write(make([]byte, maxResponseBytes+1))
		os.Exit(0)
	}
	if mode != "1" {
		return
	}
	fmt.Fprintln(os.Stderr, "private-output")
	time.Sleep(10 * time.Second)
	os.Exit(0)
}

func TestResponseLimit(t *testing.T) {
	var buffer boundedBuffer
	if _, err := buffer.Write(make([]byte, maxResponseBytes+1)); err == nil || buffer.buffer.Len() != 0 {
		t.Fatal("large response must be rejected without storing it")
	}
	// Exercise os/exec's copying path, including its io.ReaderFrom optimization.
	t.Setenv("KB_CHAT_RUNNER_HELPER", "oversize")
	runner := NewRunner(Config{Binary: os.Args[0], Timeout: 5 * time.Second})
	if _, err := runner(context.Background(), []string{"-test.run=TestRunnerHelper"}, nil); err == nil || ErrorInfo(err).Code != "KEYBASE_PROCESS_FAILED" {
		t.Fatalf("oversize subprocess output must fail: %v", err)
	}
}
