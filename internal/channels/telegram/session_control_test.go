package telegram

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/nextlevelbuilder/goclaw/internal/channels"
	"github.com/nextlevelbuilder/goclaw/internal/providers"
	"github.com/nextlevelbuilder/goclaw/internal/store"
)

type telegramSessionControlStore struct {
	sessions map[string]*store.SessionData
	meta     map[string]map[string]string
}

func newTelegramSessionControlStore() *telegramSessionControlStore {
	return &telegramSessionControlStore{
		sessions: make(map[string]*store.SessionData),
		meta:     make(map[string]map[string]string),
	}
}

func (s *telegramSessionControlStore) GetOrCreate(_ context.Context, key string) *store.SessionData {
	if d, ok := s.sessions[key]; ok {
		return d
	}
	now := time.Now()
	d := &store.SessionData{Key: key, Created: now, Updated: now}
	s.sessions[key] = d
	return d
}
func (s *telegramSessionControlStore) Get(_ context.Context, key string) *store.SessionData {
	return s.sessions[key]
}
func (s *telegramSessionControlStore) AddMessage(context.Context, string, providers.Message) {}
func (s *telegramSessionControlStore) GetHistory(context.Context, string) []providers.Message {
	return nil
}
func (s *telegramSessionControlStore) GetSummary(context.Context, string) string  { return "" }
func (s *telegramSessionControlStore) SetSummary(context.Context, string, string) {}
func (s *telegramSessionControlStore) GetLabel(_ context.Context, key string) string {
	if d := s.sessions[key]; d != nil {
		return d.Label
	}
	return ""
}
func (s *telegramSessionControlStore) SetLabel(_ context.Context, key, label string) {
	s.GetOrCreate(context.Background(), key).Label = label
}
func (s *telegramSessionControlStore) SetAgentInfo(context.Context, string, uuid.UUID, string) {}
func (s *telegramSessionControlStore) TruncateHistory(context.Context, string, int)            {}
func (s *telegramSessionControlStore) SetHistory(context.Context, string, []providers.Message) {}
func (s *telegramSessionControlStore) Reset(context.Context, string)                           {}
func (s *telegramSessionControlStore) Delete(context.Context, string) error                    { return nil }
func (s *telegramSessionControlStore) Save(context.Context, string) error                      { return nil }
func (s *telegramSessionControlStore) UpdateMetadata(context.Context, string, string, string, string) {
}
func (s *telegramSessionControlStore) AccumulateTokens(context.Context, string, int64, int64) {}
func (s *telegramSessionControlStore) IncrementCompaction(context.Context, string)            {}
func (s *telegramSessionControlStore) GetCompactionCount(context.Context, string) int         { return 0 }
func (s *telegramSessionControlStore) GetMemoryFlushCompactionCount(context.Context, string) int {
	return 0
}
func (s *telegramSessionControlStore) SetMemoryFlushDone(context.Context, string) {}
func (s *telegramSessionControlStore) GetSessionMetadata(_ context.Context, key string) map[string]string {
	return s.meta[key]
}
func (s *telegramSessionControlStore) SetSessionMetadata(_ context.Context, key string, metadata map[string]string) {
	if s.meta[key] == nil {
		s.meta[key] = make(map[string]string)
	}
	for k, v := range metadata {
		s.meta[key][k] = v
	}
}
func (s *telegramSessionControlStore) SetSpawnInfo(context.Context, string, string, int)     {}
func (s *telegramSessionControlStore) SetContextWindow(context.Context, string, int)         {}
func (s *telegramSessionControlStore) GetContextWindow(context.Context, string) int          { return 0 }
func (s *telegramSessionControlStore) SetLastPromptTokens(context.Context, string, int, int) {}
func (s *telegramSessionControlStore) GetLastPromptTokens(context.Context, string) (int, int) {
	return 0, 0
}
func (s *telegramSessionControlStore) List(_ context.Context, agentID string) []store.SessionInfo {
	var out []store.SessionInfo
	prefix := "agent:" + agentID + ":"
	for _, d := range s.sessions {
		if agentID == "" || len(d.Key) >= len(prefix) && d.Key[:len(prefix)] == prefix {
			out = append(out, store.SessionInfo{
				Key:      d.Key,
				Updated:  d.Updated,
				Label:    d.Label,
				Metadata: d.Metadata,
			})
		}
	}
	return out
}
func (s *telegramSessionControlStore) ListPaged(context.Context, store.SessionListOpts) store.SessionListResult {
	return store.SessionListResult{}
}
func (s *telegramSessionControlStore) ListPagedRich(context.Context, store.SessionListOpts) store.SessionListRichResult {
	return store.SessionListRichResult{}
}
func (s *telegramSessionControlStore) LastUsedChannel(context.Context, string) (string, string) {
	return "", ""
}

func TestSelectableSessions_ExcludesInternalAndCurrent(t *testing.T) {
	ss := newTelegramSessionControlStore()
	now := time.Now()
	controlKey := "agent:default:telegram:direct:386246614"
	ss.sessions[controlKey] = &store.SessionData{Key: controlKey, Updated: now}
	ss.sessions["agent:default:ws:direct:chat-1"] = &store.SessionData{Key: "agent:default:ws:direct:chat-1", Label: "Web Chat", Updated: now}
	ss.sessions["agent:default:subagent:worker"] = &store.SessionData{Key: "agent:default:subagent:worker", Updated: now}
	ss.sessions["agent:default:heartbeat"] = &store.SessionData{Key: "agent:default:heartbeat", Updated: now}
	ss.sessions["agent:default:team:team-1:user-1"] = &store.SessionData{Key: "agent:default:team:team-1:user-1", Updated: now}

	ch := &Channel{BaseChannel: channels.NewBaseChannel("telegram", nil, nil), sessionStore: ss}
	ch.SetAgentID("default")

	got := ch.selectableSessions(context.Background(), controlKey)
	if len(got) != 1 {
		t.Fatalf("selectableSessions len = %d, want 1", len(got))
	}
	if got[0].Key != "agent:default:ws:direct:chat-1" {
		t.Fatalf("selectable session = %q", got[0].Key)
	}
}

func TestResolveSessionSelection_ByIndexAndPersist(t *testing.T) {
	ss := newTelegramSessionControlStore()
	now := time.Now()
	controlKey := "agent:default:telegram:direct:386246614"
	targetKey := "agent:default:ws:direct:chat-1"
	ss.sessions[targetKey] = &store.SessionData{Key: targetKey, Label: "Web Chat", Updated: now}

	ch := &Channel{BaseChannel: channels.NewBaseChannel("telegram", nil, nil), sessionStore: ss}
	ch.SetAgentID("default")

	selected, err := ch.resolveSessionSelection(context.Background(), controlKey, "1")
	if err != nil {
		t.Fatalf("resolveSessionSelection() error: %v", err)
	}
	if selected.Key != targetKey {
		t.Fatalf("selected key = %q, want %q", selected.Key, targetKey)
	}
	if err := ch.setSelectedSessionKey(context.Background(), controlKey, targetKey); err != nil {
		t.Fatalf("setSelectedSessionKey() error: %v", err)
	}
	if got := ch.selectedSessionKey(context.Background(), controlKey); got != targetKey {
		t.Fatalf("selectedSessionKey = %q, want %q", got, targetKey)
	}
}
