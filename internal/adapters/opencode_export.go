package adapters

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/sergpolozov/agentbridge/internal/model"
)

type openCodeExport struct {
	Info     openCodeSession   `json:"info"`
	Messages []openCodeMessage `json:"messages"`
}
type openCodeSession struct {
	ID        string                     `json:"id"`
	Directory string                     `json:"directory"`
	Title     string                     `json:"title"`
	Agent     string                     `json:"agent"`
	Model     json.RawMessage            `json:"model"`
	Tokens    openCodeTokens             `json:"tokens"`
	Time      map[string]json.RawMessage `json:"time"`
	Location  struct {
		Directory string `json:"directory"`
	} `json:"location"`
}
type openCodeTokens struct {
	Input     int64 `json:"input"`
	Output    int64 `json:"output"`
	Reasoning int64 `json:"reasoning"`
	Cache     struct {
		Read  int64 `json:"read"`
		Write int64 `json:"write"`
	} `json:"cache"`
}
type openCodeMessage struct {
	Info struct {
		ID         string                     `json:"id"`
		Role       string                     `json:"role"`
		Time       map[string]json.RawMessage `json:"time"`
		ModelID    string                     `json:"modelID"`
		ProviderID string                     `json:"providerID"`
	} `json:"info"`
	Parts []openCodePart `json:"parts"`
}
type openCodePart struct {
	ID     string `json:"id"`
	Type   string `json:"type"`
	Text   string `json:"text"`
	Tool   string `json:"tool"`
	CallID string `json:"callID"`
	State  struct {
		Input  json.RawMessage `json:"input"`
		Output string          `json:"output"`
		Error  string          `json:"error"`
		Status string          `json:"status"`
	} `json:"state"`
}

func (i openCodeSession) directory() string {
	if i.Directory != "" {
		return i.Directory
	}
	return i.Location.Directory
}
func (i openCodeSession) created() int64 { return timestampMillis(i.Time["created"]) }
func (i openCodeSession) updated() int64 { return timestampMillis(i.Time["updated"]) }
func (i openCodeSession) modelName() string {
	if len(i.Model) == 0 {
		return ""
	}
	var m struct {
		ID         string `json:"id"`
		ModelID    string `json:"modelID"`
		ProviderID string `json:"providerID"`
	}
	_ = json.Unmarshal(i.Model, &m)
	if m.ID == "" {
		m.ID = m.ModelID
	}
	return strings.Trim(strings.Join([]string{m.ProviderID, m.ID}, "/"), "/")
}

func timestampMillis(raw json.RawMessage) int64 {
	if len(raw) == 0 {
		return 0
	}
	var number int64
	if json.Unmarshal(raw, &number) == nil {
		return number
	}
	var value string
	if json.Unmarshal(raw, &value) != nil {
		return 0
	}
	if n, err := strconv.ParseInt(value, 10, 64); err == nil {
		return n
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if parsed, err := time.Parse(layout, value); err == nil {
			return parsed.UnixMilli()
		}
	}
	return 0
}
func (i openCodeSession) usage() model.TokenUsage {
	return model.TokenUsage{Input: i.Tokens.Input, Output: i.Tokens.Output, Reasoning: i.Tokens.Reasoning, CacheRead: i.Tokens.Cache.Read, CacheWrite: i.Tokens.Cache.Write}
}

func (x openCodeExport) events(agent model.AgentProvider) []model.Event {
	var out []model.Event
	for _, message := range x.Messages {
		stamp := timestampMillis(message.Info.Time["created"])
		ts := time.UnixMilli(stamp).UTC()
		for _, part := range message.Parts {
			var typ model.EventType
			var title, body string
			switch part.Type {
			case "text":
				if strings.TrimSpace(part.Text) == "" {
					continue
				}
				if message.Info.Role == "user" {
					typ, title = model.EventUserMessage, "User prompt"
				} else {
					typ, title = model.EventAgentMessage, "OpenCode response"
				}
				body = part.Text
			case "tool":
				if part.Tool == "" {
					continue
				}
				if len(part.State.Input) == 0 && (part.State.Output != "" || part.State.Error != "") {
					typ, title, body = model.EventToolResult, "Tool result: "+part.Tool, part.State.Output+part.State.Error
				} else {
					typ, title, body = model.EventToolCall, "Tool: "+part.Tool, string(part.State.Input)
				}
			default:
				continue
			}
			out = append(out, makeOpenCodeEvent(agent, x.Info.ID, message.Info.ID, part.ID, typ, title, body, ts))
			if part.Type == "tool" && typ == model.EventToolCall && (part.State.Output != "" || part.State.Error != "") {
				out = append(out, makeOpenCodeEvent(agent, x.Info.ID, message.Info.ID, part.ID+":result", model.EventToolResult, "Tool result: "+part.Tool, part.State.Output+part.State.Error, ts))
			}
		}
	}
	return out
}

func makeOpenCodeEvent(agent model.AgentProvider, sessionID, messageID, partID string, typ model.EventType, title, body string, ts time.Time) model.Event {
	stableKey := messageID + ":" + partID + ":" + string(typ)
	id := deterministicEventID(agent, sessionID, 0, typ, stableKey)
	return model.Event{ID: id, SessionID: sessionID, Agent: agent, Type: typ, Title: title, Content: body, Timestamp: ts, Metadata: map[string]string{"opencode_part_key": stableKey},
		Provenance: model.Provenance{Source: "opencode:" + sessionID, Agent: agent, SessionID: sessionID, Timestamp: ts, Confidence: model.ConfidenceObserved}}
}
