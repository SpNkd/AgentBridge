package adapters

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/sergpolozov/agentbridge/internal/model"
	"github.com/sergpolozov/agentbridge/internal/resolver"
)

type nativeV2Message struct {
	ID       string          `json:"id"`
	Text     string          `json:"text"`
	Time     nativeV2Time    `json:"time"`
	Model    nativeV2Model   `json:"model"`
	Tokens   nativeV2Tokens  `json:"tokens"`
	Agent    string          `json:"agent"`
	Metadata json.RawMessage `json:"metadata"`
}

type nativeV2Time struct {
	Created int64 `json:"created"`
}

type nativeV2Model struct {
	ID         string `json:"id"`
	ModelID    string `json:"modelID"`
	ProviderID string `json:"providerID"`
}

type nativeV2Tokens struct {
	Input     int64 `json:"input"`
	Output    int64 `json:"output"`
	Reasoning int64 `json:"reasoning"`
	Cache     struct {
		Read  int64 `json:"read"`
		Write int64 `json:"write"`
	} `json:"cache"`
}

type nativeV2Part struct {
	ID    string        `json:"id"`
	Type  string        `json:"type"`
	Text  string        `json:"text"`
	Name  string        `json:"name"`
	State nativeV2State `json:"state"`
}

type nativeV2State struct {
	Input   json.RawMessage `json:"input"`
	Content []struct {
		Text string `json:"text"`
	} `json:"content"`
	Error struct {
		Message string `json:"message"`
	} `json:"error"`
	Status string `json:"status"`
}

// readNativeV2Session converts OpenCode's current normalized SQLite tables to
// the same snapshot model as `opencode export`. The source database is opened
// query-only, and the stored workspace is checked again before reading history.
func (a *OpenCodeAdapter) readNativeV2Session(sess DiscoveredSession) (openCodeExport, []byte, error) {
	path, err := a.databasePath()
	if err != nil {
		return openCodeExport{}, nil, err
	}
	dsn := "file:" + filepathToURL(path) + "?mode=ro&_pragma=busy_timeout(5000)&_pragma=query_only(1)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return openCodeExport{}, nil, err
	}
	defer func() { _ = db.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		return openCodeExport{}, nil, err
	}

	var session struct {
		ID, Directory, Title, Agent, Model              string
		Created, Updated                                int64
		Input, Output, Reasoning, CacheRead, CacheWrite int64
	}
	err = db.QueryRowContext(ctx, `SELECT id,directory,COALESCE(title,''),COALESCE(agent,''),COALESCE(model,''),time_created,time_updated,tokens_input,tokens_output,tokens_reasoning,tokens_cache_read,tokens_cache_write FROM session_v2 WHERE id=?`, sess.ID).Scan(
		&session.ID, &session.Directory, &session.Title, &session.Agent, &session.Model, &session.Created, &session.Updated,
		&session.Input, &session.Output, &session.Reasoning, &session.CacheRead, &session.CacheWrite)
	if err != nil {
		return openCodeExport{}, nil, fmt.Errorf("read OpenCode V2 session metadata: %w", err)
	}
	directory := resolver.Canonicalize(session.Directory)
	if !resolver.MatchesProject(model.Project{CanonicalPath: sess.Workspace}, directory, resolver.DetectGit(directory)) {
		return openCodeExport{}, nil, fmt.Errorf("OpenCode V2 session directory is outside the bound project")
	}

	var modelInfo nativeV2Model
	_ = json.Unmarshal([]byte(session.Model), &modelInfo)
	modelID := modelInfo.ID
	if modelID == "" {
		modelID = modelInfo.ModelID
	}
	exported := openCodeExport{}
	exported.Info.ID, exported.Info.Directory, exported.Info.Title, exported.Info.Agent = session.ID, directory, session.Title, session.Agent
	exported.Info.Model, _ = json.Marshal(struct {
		ID         string `json:"id"`
		ModelID    string `json:"modelID,omitempty"`
		ProviderID string `json:"providerID"`
	}{ID: modelID, ProviderID: modelInfo.ProviderID})
	exported.Info.Tokens = openCodeTokens{Input: session.Input, Output: session.Output, Reasoning: session.Reasoning}
	exported.Info.Tokens.Cache.Read, exported.Info.Tokens.Cache.Write = session.CacheRead, session.CacheWrite
	exported.Info.Time = map[string]json.RawMessage{
		"created": json.RawMessage(fmt.Sprintf("%d", session.Created)),
		"updated": json.RawMessage(fmt.Sprintf("%d", session.Updated)),
	}

	messages, err := db.QueryContext(ctx, `SELECT id,type,data,time_created FROM session_message WHERE session_id=? ORDER BY seq`, sess.ID)
	if err != nil {
		return openCodeExport{}, nil, fmt.Errorf("query OpenCode V2 messages: %w", err)
	}
	defer func() { _ = messages.Close() }()
	for messages.Next() {
		var id, role string
		var raw []byte
		var created int64
		if err := messages.Scan(&id, &role, &raw, &created); err != nil {
			return openCodeExport{}, nil, err
		}
		var data nativeV2Message
		if err := json.Unmarshal(raw, &data); err != nil {
			return openCodeExport{}, nil, fmt.Errorf("decode OpenCode V2 message: %w", err)
		}
		if role != "user" && role != "assistant" {
			continue
		}
		message := openCodeMessage{}
		message.Info.ID, message.Info.Role = id, role
		message.Info.Time = map[string]json.RawMessage{"created": json.RawMessage(fmt.Sprintf("%d", created))}
		message.Info.ModelID, message.Info.ProviderID = data.Model.ID, data.Model.ProviderID
		if role == "user" && strings.TrimSpace(data.Text) != "" {
			message.Parts = append(message.Parts, openCodePart{ID: id + ":text", Type: "text", Text: data.Text})
		}
		if role == "assistant" {
			parts, err := readNativeV2Parts(ctx, db, sess.ID, id)
			if err != nil {
				return openCodeExport{}, nil, err
			}
			message.Parts = parts
		}
		exported.Messages = append(exported.Messages, message)
	}
	if err := messages.Err(); err != nil {
		return openCodeExport{}, nil, err
	}
	data, err := json.Marshal(exported)
	if err != nil {
		return openCodeExport{}, nil, err
	}
	return exported, data, nil
}

func readNativeV2Parts(ctx context.Context, db *sql.DB, sessionID, messageID string) ([]openCodePart, error) {
	rows, err := db.QueryContext(ctx, `SELECT ordinal,type,data FROM session_part WHERE session_id=? AND message_id=? ORDER BY ordinal`, sessionID, messageID)
	if err != nil {
		return nil, fmt.Errorf("query OpenCode V2 parts: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var parts []openCodePart
	for rows.Next() {
		var ordinal int
		var typ string
		var raw []byte
		if err := rows.Scan(&ordinal, &typ, &raw); err != nil {
			return nil, err
		}
		var data nativeV2Part
		if err := json.Unmarshal(raw, &data); err != nil {
			return nil, fmt.Errorf("decode OpenCode V2 part: %w", err)
		}
		part := openCodePart{ID: data.ID, Type: typ, Text: data.Text, Tool: data.Name, CallID: data.ID}
		if part.ID == "" {
			part.ID = fmt.Sprintf("ordinal-%d", ordinal)
		}
		part.State.Input = append([]byte(nil), data.State.Input...)
		part.State.Status = data.State.Status
		if len(data.State.Content) > 0 {
			texts := make([]string, 0, len(data.State.Content))
			for _, item := range data.State.Content {
				if item.Text != "" {
					texts = append(texts, item.Text)
				}
			}
			part.State.Output = strings.Join(texts, "\n")
		}
		part.State.Error = data.State.Error.Message
		parts = append(parts, part)
	}
	return parts, rows.Err()
}

func filepathToURL(path string) string { return strings.ReplaceAll(path, "\\", "/") }
