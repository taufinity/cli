package commands

import (
	"bytes"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// These fixtures are handwritten from Studio's json tags: studio context and
// agent picker mirror api/handlers/chat/studio_context.go; conversation
// messages and agent_answer mirror pkg/database/chat_message.go and
// pkg/database/agent_answer_response.go in ai-site-gen.
type agentAskServerOptions struct {
	createdAgent *string
	createdNull  bool
	blockPoll    bool
	messagesHit  *int
}

func agentAskServer(t *testing.T, status string, cost any, withAgents bool) *httptest.Server {
	return agentAskServerWithOptions(t, status, cost, withAgents, agentAskServerOptions{})
}

func agentAskServerWithOptions(t *testing.T, status string, cost any, withAgents bool, options agentAskServerOptions) *httptest.Server {
	t.Helper()
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/chat/studio":
			if !withAgents {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"error":"login required"}`))
				return
			}
			_, _ = w.Write([]byte(`{"widget_id":7,"agent_switching":true,"agents":[{"agent_id":"ag_4","display_name":"Finance analyst","enabled":true,"askable":true,"estimate":{}}]}`))
		case "/api/widgets/7/conversations":
			if options.createdNull {
				_, _ = w.Write([]byte(`{"uuid":"conv_1","agent":null,"messages":[]}`))
			} else if options.createdAgent != nil {
				_, _ = w.Write([]byte(`{"uuid":"conv_1","agent":{"agent_id":"ag_9","display_name":"Other agent"},"messages":[]}`))
			} else {
				_, _ = w.Write([]byte(`{"uuid":"conv_1","agent":{"agent_id":"ag_4","display_name":"Finance analyst"},"messages":[]}`))
			}
		case "/api/chat/conversations/conv_1/messages":
			if options.messagesHit != nil {
				*options.messagesHit = *options.messagesHit + 1
			}
			_, _ = w.Write([]byte(`{"user_message":{"role":"user","content":"question"},"assistant_message":{"role":"assistant","content":"Working","poll_status":"pending"},"poll_token":"poll_1"}`))
		case "/api/chat/conversations/conv_1":
			if options.blockPoll {
				<-r.Context().Done()
				return
			}
			answer := map[string]any{"agent_id": "ag_4", "status": status, "sources": []any{map[string]any{"kind": "knowledge", "title": "Invoices"}}}
			if cost != nil {
				answer["cost"] = cost
			}
			body := map[string]any{"id": "conv_1", "widget_id": 7, "messages": []any{map[string]any{"role": "assistant", "content": "The answer", "token_count": 42, "agent_answer": answer}}}
			_ = json.NewEncoder(w).Encode(body)
		default:
			http.NotFound(w, r)
		}
	})
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &httptest.Server{Listener: listener, Config: &http.Server{Handler: h}}
	s.Start()
	return s
}

func executeAgentAskTestWithTimeout(t *testing.T, serverURL, agent, format string, timeout time.Duration) (int, string) {
	t.Helper()
	var out bytes.Buffer
	rootCmd.SetOut(&out)
	t.Cleanup(func() { rootCmd.SetOut(nil); rootCmd.SetErr(nil) })
	flagAPIURL, flagOrg, flagFormat, agentAskTimeout = serverURL, "12", format, timeout
	cfg = nil
	rootCmd.SetArgs([]string{"--api-url", serverURL, "agent", "ask", agent, "question", "--format", format})
	err := rootCmd.Execute()
	if err == nil {
		return 0, out.String()
	}
	if e, ok := err.(*ExitError); ok {
		return e.Code, out.String()
	}
	return 1, out.String()
}

func executeAgentAskTest(t *testing.T, serverURL, agent, format string) (int, string) {
	return executeAgentAskTestWithTimeout(t, serverURL, agent, format, 5*time.Second)
}

func TestAgentAsk(t *testing.T) {
	t.Setenv("TAUFINITY_ADMIN_TOKEN", "test-token")
	cases := []struct {
		name, status, agent string
		code                int
		withAgents          bool
	}{
		{"answered", "answered", "ag_4", 0, true},
		{"refused", "refused", "ag_4", 2, true},
		{"timed_out", "timed_out", "ag_4", 3, true},
		{"name_resolution", "answered", "Finance analyst", 0, true},
		{"auth_error", "", "ag_4", 1, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := agentAskServer(t, tc.status, 0.125, tc.withAgents)
			defer s.Close()
			code, output := executeAgentAskTest(t, s.URL, tc.agent, "table")
			if code != tc.code {
				t.Fatalf("exit code = %d, want %d", code, tc.code)
			}
			if tc.withAgents && !strings.Contains(output, "The answer") {
				t.Errorf("output lacks answer: %q", output)
			}
			if tc.withAgents && !strings.Contains(output, tc.status) {
				t.Errorf("output lacks status: %q", output)
			}
			if tc.withAgents && !strings.Contains(output, "Invoices") {
				t.Errorf("output lacks source: %q", output)
			}
		})
	}
}

func TestAgentAskJSON(t *testing.T) {
	t.Setenv("TAUFINITY_ADMIN_TOKEN", "test-token")
	for _, tc := range []struct {
		name string
		cost any
	}{{"full", 0.125}, {"no_cost", nil}} {
		t.Run(tc.name, func(t *testing.T) {
			s := agentAskServer(t, "answered", tc.cost, true)
			defer s.Close()
			code, output := executeAgentAskTest(t, s.URL, "ag_4", "json")
			if code != 0 {
				t.Fatalf("exit code = %d, want 0", code)
			}
			var got map[string]any
			if err := json.Unmarshal([]byte(output), &got); err != nil {
				t.Fatalf("JSON output: %v (%q)", err, output)
			}
			for _, key := range []string{"answer", "sources", "status", "tokens", "cost"} {
				if _, ok := got[key]; !ok {
					t.Errorf("missing JSON key %q", key)
				}
			}
			if got["answer"] != "The answer" {
				t.Errorf("answer = %#v, want The answer", got["answer"])
			}
			if got["status"] != "answered" {
				t.Errorf("status = %#v, want answered", got["status"])
			}
			if got["tokens"] != float64(42) {
				t.Errorf("tokens = %#v, want 42", got["tokens"])
			}
			sources, ok := got["sources"].([]any)
			if !ok || len(sources) != 1 || sources[0].(map[string]any)["title"] != "Invoices" {
				t.Errorf("sources = %#v, want one Invoices source", got["sources"])
			}
			if tc.cost == nil && got["cost"] != nil {
				t.Errorf("cost = %#v, want null", got["cost"])
			}
			if tc.cost != nil && got["cost"] != float64(0.125) {
				t.Errorf("cost = %#v, want 0.125", got["cost"])
			}
		})
	}
}

func TestAgentAskTimeout(t *testing.T) {
	t.Setenv("TAUFINITY_ADMIN_TOKEN", "test-token")
	s := agentAskServerWithOptions(t, "running", 0.125, true, agentAskServerOptions{blockPoll: true})
	defer s.Close()
	code, _ := executeAgentAskTestWithTimeout(t, s.URL, "ag_4", "table", time.Second)
	if code != 3 {
		t.Fatalf("exit code = %d, want 3", code)
	}
}

func TestAgentAskRejectsConversationAgentMismatch(t *testing.T) {
	t.Setenv("TAUFINITY_ADMIN_TOKEN", "test-token")
	for _, tc := range []struct {
		name string
		opts agentAskServerOptions
	}{
		{name: "different agent", opts: agentAskServerOptions{createdAgent: new(string)}},
		{name: "missing agent", opts: agentAskServerOptions{createdNull: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			messagesHit := 0
			tc.opts.messagesHit = &messagesHit
			s := agentAskServerWithOptions(t, "answered", 0.125, true, tc.opts)
			defer s.Close()
			code, _ := executeAgentAskTest(t, s.URL, "ag_4", "table")
			if code != 2 {
				t.Fatalf("exit code = %d, want 2", code)
			}
			if messagesHit != 0 {
				t.Fatalf("messages endpoint was called %d times, want 0", messagesHit)
			}
		})
	}
}
