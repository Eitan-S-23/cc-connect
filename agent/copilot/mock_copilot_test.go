package copilot

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"testing"
	"time"
)

// TestMain intercepts test binary re-executions used as a fake copilot process.
// When CC_MOCK_COPILOT_MODE is set, we run the mock server instead of tests.
func TestMain(m *testing.M) {
	mode := os.Getenv("CC_MOCK_COPILOT_MODE")
	switch mode {
	case "list_sessions":
		runMockCopilot(handleListSessions)
		os.Exit(0)
	case "delete_session":
		runMockCopilot(handleDeleteSession)
		os.Exit(0)
	case "provider_session":
		runMockCopilot(handleProviderSession)
		os.Exit(0)
	default:
		os.Exit(m.Run())
	}
}

// mockCopilotHandler is called for each incoming JSON-RPC request.
// It should write a framed JSON-RPC response to stdout.
type mockCopilotHandler func(method string, id json.RawMessage, params json.RawMessage, w *lspWriter)

// runMockCopilot reads Content-Length framed JSON-RPC messages from stdin,
// dispatches them to handler, and exits on EOF.
func runMockCopilot(handler mockCopilotHandler) {
	reader := newLSPReader(os.Stdin)
	writer := newLSPWriter(os.Stdout)

	for {
		body, err := reader.readMessage()
		if err != nil {
			if err == io.EOF {
				return
			}
			return
		}

		var probe struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if json.Unmarshal(body, &probe) != nil {
			continue
		}
		// Only handle requests (have ID), skip notifications
		if len(probe.ID) == 0 {
			continue
		}
		handler(probe.Method, probe.ID, body, writer)
	}
}

func writeResponse(w *lspWriter, id json.RawMessage, result any) {
	res, _ := json.Marshal(result)
	_ = w.writeMessage(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"result":  json.RawMessage(res),
	})
}

func writeError(w *lspWriter, id json.RawMessage, code int, msg string) {
	_ = w.writeMessage(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"error":   map[string]any{"code": code, "message": msg},
	})
}

// handleListSessions is the mock that responds to ping + session.list.
func handleListSessions(method string, id json.RawMessage, _ json.RawMessage, w *lspWriter) {
	switch method {
	case "ping":
		writeResponse(w, id, map[string]any{"pong": true})
	case "session.list":
		summary1 := "First session"
		summary2 := "Second session"
		writeResponse(w, id, map[string]any{
			"sessions": []map[string]any{
				{
					"sessionId":    "sess-001",
					"startTime":    time.Now().Format(time.RFC3339),
					"modifiedTime": time.Now().Format(time.RFC3339),
					"summary":      &summary1,
				},
				{
					"sessionId":    "sess-002",
					"startTime":    time.Now().Format(time.RFC3339),
					"modifiedTime": time.Now().Format(time.RFC3339),
					"summary":      &summary2,
				},
			},
		})
	default:
		writeError(w, id, -32601, fmt.Sprintf("method not found: %s", method))
	}
}

// handleProviderSession 校验 StartProviderSession 传入的会话配置与环境变量。
func handleProviderSession(method string, id json.RawMessage, params json.RawMessage, w *lspWriter) {
	switch method {
	case "ping":
		writeResponse(w, id, map[string]any{"pong": true})
	case "session.resume":
		var envelope struct {
			Params copilotSessionConfig `json:"params"`
		}
		if err := json.Unmarshal(params, &envelope); err != nil {
			writeError(w, id, -32602, err.Error())
			return
		}
		cfg := envelope.Params
		if cfg.SessionID != os.Getenv("CC_MOCK_EXPECT_SESSION") ||
			cfg.Model != os.Getenv("CC_MOCK_EXPECT_MODEL") ||
			cfg.Provider == nil ||
			cfg.Provider.BaseURL != os.Getenv("CC_MOCK_EXPECT_BASE_URL") ||
			cfg.Provider.APIKey != os.Getenv("CC_MOCK_EXPECT_API_KEY") ||
			os.Getenv("COPILOT_PROVIDER_API_KEY") != os.Getenv("CC_MOCK_EXPECT_API_KEY") {
			writeError(w, id, -32000, fmt.Sprintf("provider session mismatch: %+v", cfg))
			return
		}
		writeResponse(w, id, map[string]any{"success": true})
	default:
		writeError(w, id, -32601, fmt.Sprintf("method not found: %s", method))
	}
}

// handleDeleteSession is the mock that responds to ping + session.delete.
func handleDeleteSession(method string, id json.RawMessage, _ json.RawMessage, w *lspWriter) {
	switch method {
	case "ping":
		writeResponse(w, id, map[string]any{"pong": true})
	case "session.delete":
		writeResponse(w, id, map[string]any{"success": true})
	default:
		writeError(w, id, -32601, fmt.Sprintf("method not found: %s", method))
	}
}
