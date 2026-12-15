package commands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/taufinity/cli/internal/api"
)

var agentAskTimeout time.Duration

var agentAskCmd = &cobra.Command{
	Use:   "ask <agent> <question>",
	Short: "Ask one of your Studio agents a question",
	Args:  cobra.ExactArgs(2),
	RunE:  runAgentAsk,
}

func init() {
	agentCmd.Hidden = false
	agentCmd.Short = "Ask and inspect Studio agents"
	agentAskCmd.Flags().DurationVar(&agentAskTimeout, "timeout", 5*time.Minute, "Maximum time to wait for the agent")
	agentCmd.AddCommand(agentAskCmd)
}

// These wire types mirror Studio's chat response structs. In particular,
// AgentAnswer and AgentAnswerSource mirror pkg/database/agent_answer_response.go
// in ai-site-gen, and the conversation fields mirror its chat conversation
// response structs. They deliberately retain Studio's json tags.
type agentStudioContext struct {
	WidgetID       *uint             `json:"widget_id"`
	AgentSwitching bool              `json:"agent_switching"`
	Agents         []agentStudioItem `json:"agents,omitempty"`
}

type agentStudioItem struct {
	AgentID     string `json:"agent_id"`
	DisplayName string `json:"display_name"`
}

type agentConversation struct {
	UUID     string             `json:"uuid"`
	Agent    *agentStudioItem   `json:"agent"`
	Messages []agentChatMessage `json:"messages"`
}

type agentChatMessage struct {
	Role        string       `json:"role"`
	Content     string       `json:"content"`
	PollStatus  string       `json:"poll_status,omitempty"`
	TokenCount  int          `json:"token_count,omitempty"`
	AgentAnswer *agentAnswer `json:"agent_answer,omitempty"`
}

type agentAnswer struct {
	AgentID string              `json:"agent_id"`
	Status  string              `json:"status"`
	Sources []agentAnswerSource `json:"sources"`
	Cost    *float64            `json:"cost,omitempty"`
}

type agentAnswerSource struct {
	Kind     string   `json:"kind"`
	FileID   uint     `json:"file_id,omitempty"`
	FileUUID string   `json:"file_uuid,omitempty"`
	Title    string   `json:"title,omitempty"`
	Tags     []string `json:"tags,omitempty"`
	Package  string   `json:"package,omitempty"`
	Host     string   `json:"host,omitempty"`
	URL      string   `json:"url,omitempty"`
}

type agentAskResult struct {
	Answer  string              `json:"answer"`
	Sources []agentAnswerSource `json:"sources"`
	Status  string              `json:"status"`
	Tokens  int                 `json:"tokens"`
	Cost    *float64            `json:"cost"`
}

func runAgentAsk(cmd *cobra.Command, args []string) error {
	if agentAskTimeout <= 0 {
		return &ExitError{Code: 2, Err: fmt.Errorf("--timeout must be positive")}
	}
	format := GetFormat()
	if format != "table" && format != "json" {
		return &ExitError{Code: 2, Err: fmt.Errorf("--format must be table or json")}
	}

	client := api.New(GetAPIURL())
	client.SetDebug(IsDebug())
	if org := GetOrg(); org != "" {
		client.SetOrg(org)
	}
	ctx, cancel := context.WithTimeout(cmd.Context(), agentAskTimeout)
	defer cancel()

	studioResp, err := client.GetWithAuth(ctx, "/api/chat/studio")
	if err != nil {
		return agentAskRequestError(ctx, err)
	}
	if !studioResp.IsSuccess() {
		return agentAskHTTPError(studioResp.StatusCode, studioResp.Body)
	}
	var studio agentStudioContext
	if err := json.Unmarshal(studioResp.Body, &studio); err != nil {
		return agentAskError(1, fmt.Errorf("read Studio chat settings: %w", err))
	}
	if !studio.AgentSwitching || studio.WidgetID == nil {
		return agentAskError(2, fmt.Errorf("agent chat is not available; nothing was sent"))
	}
	agentID, err := resolveAgent(args[0], studio.Agents)
	if err != nil {
		return agentAskError(1, err)
	}

	create, err := client.PostJSONWithAuth(ctx, fmt.Sprintf("/api/widgets/%d/conversations", *studio.WidgetID), map[string]string{"agent_id": agentID})
	if err != nil {
		return agentAskRequestError(ctx, err)
	}
	if !create.IsSuccess() {
		return agentAskHTTPError(create.StatusCode, create.Body)
	}
	var conversation agentConversation
	if err := json.Unmarshal(create.Body, &conversation); err != nil || conversation.UUID == "" {
		return agentAskError(2, fmt.Errorf("Studio did not return a conversation"))
	}
	if conversation.Agent == nil || !sameAgentID(conversation.Agent.AgentID, agentID) {
		return agentAskError(2, fmt.Errorf("Studio returned a conversation for a different agent; nothing was sent"))
	}

	sent, err := client.PostJSONWithAuth(ctx, "/api/chat/conversations/"+url.PathEscape(conversation.UUID)+"/messages", map[string]string{"content": args[1]})
	if err != nil {
		return agentAskRequestError(ctx, err)
	}
	if !sent.IsSuccess() {
		return agentAskHTTPError(sent.StatusCode, sent.Body)
	}

	result, err := pollAgentConversation(ctx, client, conversation.UUID, agentID)
	if err != nil {
		if exitErr, ok := err.(*ExitError); ok {
			return exitErr
		}
		if ctx.Err() != nil {
			return &ExitError{Code: 3, Err: fmt.Errorf("agent ask timed out")}
		}
		return agentAskError(2, err)
	}
	if format == "json" {
		if err := json.NewEncoder(cmd.OutOrStdout()).Encode(result); err != nil {
			return err
		}
	} else {
		fmt.Fprintf(cmd.OutOrStdout(), "Answer: %s\nStatus: %s\nTokens: %d\n", result.Answer, result.Status, result.Tokens)
		if result.Cost != nil {
			fmt.Fprintf(cmd.OutOrStdout(), "Cost: %.6f\n", *result.Cost)
		}
		fmt.Fprintln(cmd.OutOrStdout(), "Sources:")
		for _, source := range result.Sources {
			fmt.Fprintf(cmd.OutOrStdout(), "- %s\n", source.Title)
		}
	}
	if result.Status == "timed_out" {
		return &ExitError{Code: 3}
	}
	if result.Status != "answered" {
		return &ExitError{Code: 2}
	}
	return nil
}

func resolveAgent(value string, agents []agentStudioItem) (string, error) {
	value = strings.TrimSpace(value)
	for _, a := range agents {
		if sameAgentID(a.AgentID, value) {
			return a.AgentID, nil
		}
	}
	var found string
	for _, a := range agents {
		if strings.EqualFold(a.DisplayName, value) {
			if found != "" {
				return "", fmt.Errorf("agent name %q is ambiguous", value)
			}
			found = a.AgentID
		}
	}
	if found == "" {
		return "", fmt.Errorf("agent %q was not found", value)
	}
	return found, nil
}

func sameAgentID(a, b string) bool {
	return strings.TrimPrefix(strings.TrimSpace(a), "ag_") != "" &&
		strings.TrimPrefix(strings.TrimSpace(a), "ag_") == strings.TrimPrefix(strings.TrimSpace(b), "ag_")
}

func pollAgentConversation(ctx context.Context, client *api.Client, id, agentID string) (agentAskResult, error) {
	for {
		resp, err := client.GetWithAuth(ctx, "/api/chat/conversations/"+url.PathEscape(id))
		if err != nil {
			return agentAskResult{}, err
		}
		if !resp.IsSuccess() {
			return agentAskResult{}, agentAskHTTPErrorValue(resp.StatusCode, resp.Body)
		}
		var conv agentConversation
		if err := json.Unmarshal(resp.Body, &conv); err != nil {
			return agentAskResult{}, err
		}
		for i := len(conv.Messages) - 1; i >= 0; i-- {
			m := conv.Messages[i]
			if m.Role != "assistant" || m.AgentAnswer == nil {
				continue
			}
			a := m.AgentAnswer
			if a.AgentID != "" && !sameAgentID(a.AgentID, agentID) {
				continue
			}
			if a.Status == "queued" || a.Status == "running" {
				break
			}
			return agentAskResult{Answer: m.Content, Sources: a.Sources, Status: a.Status, Tokens: m.TokenCount, Cost: a.Cost}, nil
		}
		select {
		case <-ctx.Done():
			return agentAskResult{}, ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

func agentAskError(code int, err error) error         { return &ExitError{Code: code, Err: err} }
func agentAskHTTPError(status int, body []byte) error { return agentAskHTTPErrorValue(status, body) }

// A timeout is a distinct user-visible outcome even when it happens while
// Studio is still creating the conversation or accepting the message. Keep
// that consistent with the polling timeout instead of reporting a generic
// request failure (exit 1).
func agentAskRequestError(ctx context.Context, err error) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) {
		return &ExitError{Code: 3, Err: fmt.Errorf("agent ask timed out")}
	}
	return agentAskError(1, err)
}

func agentAskHTTPErrorValue(status int, body []byte) error {
	code := 2
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		code = 1
	}
	return &ExitError{Code: code, Err: fmt.Errorf("Studio request failed (HTTP %d): %s", status, serverErrorText(body))}
}
