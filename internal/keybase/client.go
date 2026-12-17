// Package keybase calls the official Keybase CLI using the existing desktop session.
package keybase

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"time"
)

type Object = map[string]any

// Error is safe to show without exposing subprocess output or credentials.
type Error struct {
	Code    string `json:"code"`
	Message string `json:"error"`
}

func (e *Error) Error() string { return e.Message }

func ErrorInfo(err error) *Error {
	var known *Error
	if errors.As(err, &known) {
		return known
	}
	return &Error{Code: "REQUEST_FAILED", Message: err.Error()}
}

type Config struct {
	Binary   string
	Timeout  time.Duration
	ReadOnly bool
}

func LoadConfig(getenv func(string) string) (Config, error) {
	c := Config{Binary: getenv("KEYBASE_BIN"), Timeout: time.Minute}
	switch getenv("KEYBASE_READ_ONLY") {
	case "", "0":
	case "1":
		c.ReadOnly = true
	default:
		return c, errors.New("KEYBASE_READ_ONLY must be 0 or 1")
	}
	if value := getenv("KEYBASE_TIMEOUT_MS"); value != "" {
		ms, err := strconv.Atoi(value)
		if err != nil || ms < 1000 || ms > 300000 {
			return c, errors.New("KEYBASE_TIMEOUT_MS must be an integer between 1000 and 300000")
		}
		c.Timeout = time.Duration(ms) * time.Millisecond
	}
	if c.Binary == "" {
		c.Binary = "keybase"
		const bundled = "/Applications/Keybase.app/Contents/SharedSupport/bin/keybase"
		if runtime.GOOS == "darwin" {
			if info, err := os.Stat(bundled); err == nil && !info.IsDir() {
				c.Binary = bundled
			}
		}
	}
	return c, nil
}

type Runner func(context.Context, []string, []byte) ([]byte, error)

const maxResponseBytes = 16 << 20

// Keep the buffer named: embedding bytes.Buffer would also expose ReadFrom,
// allowing io.Copy inside os/exec to bypass the bounded Write method.
type boundedBuffer struct{ buffer bytes.Buffer }

func (b *boundedBuffer) Write(p []byte) (int, error) {
	if len(p) > maxResponseBytes-b.buffer.Len() {
		return 0, errors.New("response exceeds size limit")
	}
	return b.buffer.Write(p)
}

func NewRunner(c Config) Runner {
	return func(ctx context.Context, args []string, input []byte) ([]byte, error) {
		ctx, cancel := context.WithTimeout(ctx, c.Timeout)
		defer cancel()
		// No shell, message text in argv, or direct access to Keybase key files.
		cmd := exec.CommandContext(ctx, c.Binary, args...)
		cmd.Stdin = bytes.NewReader(input)
		var output boundedBuffer
		cmd.Stdout = &output
		cmd.Stderr = io.Discard // Keybase diagnostics can contain private data.
		cmd.WaitDelay = time.Second
		if err := cmd.Run(); err != nil {
			if ctx.Err() != nil {
				return nil, &Error{"KEYBASE_INTERRUPTED", "The Keybase request timed out or was cancelled."}
			}
			if errors.Is(err, exec.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
				return nil, &Error{"KEYBASE_NOT_FOUND", "Keybase was not found. Install the desktop app or set KEYBASE_BIN."}
			}
			return nil, &Error{"KEYBASE_PROCESS_FAILED", "Keybase failed. Check that the desktop app is running and signed in (keybase whoami -j)."}
		}
		return output.buffer.Bytes(), nil
	}
}

type Client struct {
	Run      Runner
	ReadOnly bool
}

func (c *Client) Status(ctx context.Context) (Object, error) {
	data, err := c.Run(ctx, []string{"whoami", "-j"}, nil)
	if err != nil {
		return nil, err
	}
	return decodeObject(data)
}

func (c *Client) API(ctx context.Context, method string, options Object) (Object, error) {
	if method == "send" && c.ReadOnly {
		return nil, &Error{"READ_ONLY", "Sending is disabled by KEYBASE_READ_ONLY=1."}
	}
	input, err := json.Marshal(Object{"method": method, "params": Object{"options": options}})
	if err != nil {
		return nil, errors.New("could not encode the Keybase request")
	}
	data, err := c.Run(ctx, []string{"chat", "api"}, append(input, '\n'))
	if err != nil {
		if method == "send" && ErrorInfo(err).Code != "KEYBASE_NOT_FOUND" {
			return nil, unknownSend()
		}
		return nil, err
	}
	response, err := decodeObject(data)
	if err != nil {
		if method == "send" {
			return nil, unknownSend()
		}
		return nil, err
	}
	if response["error"] != nil {
		message := "Keybase returned an API error."
		if apiError, ok := response["error"].(map[string]any); ok {
			if detail, ok := apiError["message"].(string); ok {
				message = detail
			}
		}
		return nil, &Error{"KEYBASE_API_ERROR", message}
	}
	result, ok := response["result"].(map[string]any)
	if !ok {
		if method == "send" {
			return nil, unknownSend()
		}
		return nil, &Error{"KEYBASE_RESPONSE_INVALID", "Keybase returned a response without a result object."}
	}
	if method == "send" {
		if id, ok := result["id"].(float64); !ok || id < 1 {
			return nil, unknownSend()
		}
	}
	return result, nil
}

func decodeObject(data []byte) (Object, error) {
	var object Object
	if err := json.Unmarshal(data, &object); err != nil || object == nil {
		return nil, &Error{"KEYBASE_RESPONSE_INVALID", "Keybase returned an invalid JSON response."}
	}
	return object, nil
}

func unknownSend() error {
	return &Error{"SEND_OUTCOME_UNKNOWN", "No reliable send result was received. The message may have been delivered. Read the conversation before deciding whether to retry."}
}
