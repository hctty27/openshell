package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/hctty27/openshell/internal/apperror"
	"github.com/hctty27/openshell/internal/domain"
)

type AIModel struct {
	ID string `json:"id"`
	Name string `json:"name"`
	ContextWindow int `json:"contextWindow,omitempty"`
}

type AIProvider struct {
	ID string `json:"id"`
	Name string `json:"name"`
	BaseURL string `json:"baseUrl"`
	SecretRef string `json:"secretRef,omitempty"`
	HasKey bool `json:"hasKey"`
	Models []AIModel `json:"models"`
}

type AIFunction struct {
	Name string `json:"name"`
	Arguments string `json:"arguments"`
}

type AIToolPresentation struct {
	Icon      string `json:"icon"`
	TitleKey  string `json:"titleKey"`
	DetailArg string `json:"detailArg,omitempty"`
}

type AIToolCall struct {
	ID           string               `json:"id"`
	Type         string               `json:"type"`
	Function     AIFunction           `json:"function"`
	Presentation *AIToolPresentation  `json:"presentation,omitempty"`
}

type AIMessage struct {
	Role string `json:"role"`
	Content string `json:"content"`
	ReasoningContent string `json:"reasoning_content,omitempty"`
	ToolCalls []AIToolCall `json:"tool_calls,omitempty"`
	ToolCallID string `json:"tool_call_id,omitempty"`
	// Status and ExitCode describe a tool result for the UI. They are not
	// sent to the AI provider.
	Status string `json:"status,omitempty"`
	ExitCode *int `json:"exit_code,omitempty"`
}

type AITargetBinding struct {
	SessionID string `json:"sessionId"`
	Name string `json:"name"`
	Host string `json:"host"`
	Port int `json:"port"`
	Username string `json:"username"`
}

type AIContextStats struct {
	Window int `json:"window"`
	EstimatedTokens int `json:"estimatedTokens"`
	LastPromptTokens int `json:"lastPromptTokens"`
	CompactionCount int `json:"compactionCount"`
	IsEstimate bool `json:"isEstimate"`
}

type AIConversation struct {
	ID string `json:"id"`
	Title string `json:"title"`
	ProviderID string `json:"providerId"`
	ModelID string `json:"modelId"`
	Mode string `json:"mode"`
	Execution string `json:"execution,omitempty"`
	Scope string `json:"scope,omitempty"`
	ScopeID string `json:"scopeId,omitempty"`
	TargetNames []string `json:"targetNames"`
	TargetSessionIDs []string `json:"targetSessionIds,omitempty"`
	TargetBindings []AITargetBinding `json:"targetBindings,omitempty"`
	Messages []AIMessage `json:"messages"`
	Summary string `json:"summary,omitempty"`
	CompactedThrough int `json:"compactedThrough,omitempty"`
	CompactionCount int `json:"compactionCount,omitempty"`
	Context AIContextStats `json:"context"`
	UpdatedAt string `json:"updatedAt"`
}

func (s *Store) InitAI(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS ai_providers(id TEXT PRIMARY KEY,data TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS ai_conversations(id TEXT PRIMARY KEY,data TEXT NOT NULL);`)
	return err
}

func (s *Store) AIProviders(ctx context.Context) ([]AIProvider, error) {
	return list[AIProvider](ctx, s.db, "SELECT data FROM ai_providers ORDER BY id")
}

func (s *Store) GetAIProvider(ctx context.Context, id string) (AIProvider, error) {
	var data string
	err := s.db.QueryRowContext(ctx, "SELECT data FROM ai_providers WHERE id=?", id).Scan(&data)
	if err != nil { return AIProvider{}, err }
	var p AIProvider
	if err := unmarshalAI(data, &p); err != nil { return AIProvider{}, err }
	return p, nil
}

func (s *Store) SaveAIProvider(ctx context.Context, p AIProvider) error {
	if p.ID == "" { p.ID = domain.NewID() }
	// Key existence is derived from SecretRef, never from a frontend flag.
	p.HasKey = p.SecretRef != ""
	return s.save(ctx, "INSERT INTO ai_providers(id,data)VALUES(?,?) ON CONFLICT(id)DO UPDATE SET data=excluded.data", p.ID, p)
}

func (s *Store) DeleteAIProvider(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM ai_providers WHERE id=?", id)
	return err
}

func (s *Store) AIConversations(ctx context.Context) ([]AIConversation, error) {
	conversations, err := list[AIConversation](ctx, s.db, "SELECT data FROM ai_conversations ORDER BY json_extract(data,'$.updatedAt') DESC")
	if err != nil { return nil, err }
	// Legacy empty drafts are not visible as saved conversations.
	visible := make([]AIConversation, 0, len(conversations))
	for _, conversation := range conversations {
		if len(conversation.Messages) > 0 { visible = append(visible, conversation) }
	}
	return visible, nil
}

func (s *Store) GetAIConversation(ctx context.Context, id string) (AIConversation, error) {
	var data string
	err := s.db.QueryRowContext(ctx, "SELECT data FROM ai_conversations WHERE id=?", id).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) { return AIConversation{}, err }
	if err != nil { return AIConversation{}, err }
	var c AIConversation
	if err := unmarshalAI(data, &c); err != nil { return AIConversation{}, err }
	return c, nil
}

func (s *Store) SaveAIConversation(ctx context.Context, c AIConversation) error {
	if len(c.Messages) == 0 { return apperror.New("aiEmptyConversationNotSaved", nil) }
	c.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	c.Title = strings.TrimSpace(c.Title)
	// An empty title is shown as the localized "New conversation" label.
	return s.save(ctx, "INSERT INTO ai_conversations(id,data)VALUES(?,?) ON CONFLICT(id)DO UPDATE SET data=excluded.data", c.ID, c)
}

func (s *Store) DeleteAIConversation(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM ai_conversations WHERE id=?", id)
	return err
}

func unmarshalAI(data string, v any) error { return json.Unmarshal([]byte(data), v) }
