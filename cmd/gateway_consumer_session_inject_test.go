package cmd

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/nextlevelbuilder/goclaw/internal/agent"
	"github.com/nextlevelbuilder/goclaw/internal/bus"
	"github.com/nextlevelbuilder/goclaw/internal/config"
	"github.com/nextlevelbuilder/goclaw/internal/providers"
	"github.com/nextlevelbuilder/goclaw/internal/scheduler"
	"github.com/nextlevelbuilder/goclaw/internal/store"
	"github.com/nextlevelbuilder/goclaw/internal/tools"
)

type sessionInjectMockAgent struct {
	id string
}

func (m *sessionInjectMockAgent) ID() string { return m.id }
func (m *sessionInjectMockAgent) UUID() uuid.UUID {
	return uuid.MustParse("11111111-1111-1111-1111-111111111111")
}
func (m *sessionInjectMockAgent) OtherConfig() json.RawMessage { return nil }
func (m *sessionInjectMockAgent) Run(context.Context, agent.RunRequest) (*agent.RunResult, error) {
	return &agent.RunResult{}, nil
}
func (m *sessionInjectMockAgent) IsRunning() bool              { return false }
func (m *sessionInjectMockAgent) Model() string                { return "test-model" }
func (m *sessionInjectMockAgent) ProviderName() string         { return "test-provider" }
func (m *sessionInjectMockAgent) Provider() providers.Provider { return nil }

type sessionInjectStore struct {
	data map[string]*store.SessionData
}

func newSessionInjectStore() *sessionInjectStore {
	return &sessionInjectStore{data: make(map[string]*store.SessionData)}
}

func (s *sessionInjectStore) GetOrCreate(_ context.Context, key string) *store.SessionData {
	if d, ok := s.data[key]; ok {
		return d
	}
	now := time.Now()
	d := &store.SessionData{Key: key, Created: now, Updated: now}
	s.data[key] = d
	return d
}
func (s *sessionInjectStore) Get(_ context.Context, key string) *store.SessionData {
	return s.data[key]
}
func (s *sessionInjectStore) AddMessage(context.Context, string, providers.Message)          {}
func (s *sessionInjectStore) GetHistory(context.Context, string) []providers.Message         { return nil }
func (s *sessionInjectStore) GetSummary(context.Context, string) string                      { return "" }
func (s *sessionInjectStore) SetSummary(context.Context, string, string)                     {}
func (s *sessionInjectStore) GetLabel(context.Context, string) string                        { return "" }
func (s *sessionInjectStore) SetLabel(context.Context, string, string)                       {}
func (s *sessionInjectStore) SetAgentInfo(context.Context, string, uuid.UUID, string)        {}
func (s *sessionInjectStore) TruncateHistory(context.Context, string, int)                   {}
func (s *sessionInjectStore) SetHistory(context.Context, string, []providers.Message)        {}
func (s *sessionInjectStore) Reset(context.Context, string)                                  {}
func (s *sessionInjectStore) Delete(context.Context, string) error                           { return nil }
func (s *sessionInjectStore) Save(context.Context, string) error                             { return nil }
func (s *sessionInjectStore) UpdateMetadata(context.Context, string, string, string, string) {}
func (s *sessionInjectStore) AccumulateTokens(context.Context, string, int64, int64)         {}
func (s *sessionInjectStore) IncrementCompaction(context.Context, string)                    {}
func (s *sessionInjectStore) GetCompactionCount(context.Context, string) int                 { return 0 }
func (s *sessionInjectStore) GetMemoryFlushCompactionCount(context.Context, string) int      { return 0 }
func (s *sessionInjectStore) SetMemoryFlushDone(context.Context, string)                     {}
func (s *sessionInjectStore) GetSessionMetadata(context.Context, string) map[string]string {
	return nil
}
func (s *sessionInjectStore) SetSessionMetadata(context.Context, string, map[string]string) {}
func (s *sessionInjectStore) SetSpawnInfo(context.Context, string, string, int)             {}
func (s *sessionInjectStore) SetContextWindow(context.Context, string, int)                 {}
func (s *sessionInjectStore) GetContextWindow(context.Context, string) int                  { return 0 }
func (s *sessionInjectStore) SetLastPromptTokens(context.Context, string, int, int)         {}
func (s *sessionInjectStore) GetLastPromptTokens(context.Context, string) (int, int)        { return 0, 0 }
func (s *sessionInjectStore) List(context.Context, string) []store.SessionInfo              { return nil }
func (s *sessionInjectStore) ListPaged(context.Context, store.SessionListOpts) store.SessionListResult {
	return store.SessionListResult{}
}
func (s *sessionInjectStore) ListPagedRich(context.Context, store.SessionListOpts) store.SessionListRichResult {
	return store.SessionListRichResult{}
}
func (s *sessionInjectStore) LastUsedChannel(context.Context, string) (string, string) { return "", "" }

func TestHandleSessionInjectedMessage_RoutesToTargetSessionAndOriginChat(t *testing.T) {
	msgBus := bus.New()
	defer msgBus.Close()

	agents := agent.NewRouter()
	mockAgent := &sessionInjectMockAgent{id: "default"}
	agents.SetResolver(func(_ context.Context, agentKey string) (agent.Agent, error) {
		if agentKey == "default" {
			return mockAgent, nil
		}
		return nil, context.Canceled
	})

	reqCh := make(chan agent.RunRequest, 1)
	sched := scheduler.NewScheduler(scheduler.DefaultLanes(), scheduler.DefaultQueueConfig(), func(_ context.Context, req agent.RunRequest) (*agent.RunResult, error) {
		reqCh <- req
		return &agent.RunResult{Content: "ack from target"}, nil
	})
	defer sched.Stop()

	sessionStore := newSessionInjectStore()
	targetSessionKey := "agent:default:ws:direct:target"
	sessionStore.data[targetSessionKey] = &store.SessionData{
		Key:     targetSessionKey,
		UserID:  "session-user",
		Created: time.Now(),
		Updated: time.Now(),
	}

	deps := &ConsumerDeps{
		Cfg:        &config.Config{},
		Agents:     agents,
		Sched:      sched,
		MsgBus:     msgBus,
		SessStore:  sessionStore,
		ChannelMgr: nil,
	}

	msg := bus.InboundMessage{
		Channel:    tools.ChannelSystem,
		SenderID:   "system:session_control",
		ChatID:     "operator-chat",
		Content:    "continue this task",
		SessionKey: targetSessionKey,
		UserID:     "operator-user",
		Metadata: map[string]string{
			tools.MetaOriginChannel:  "telegram",
			tools.MetaOriginChatID:   "386246614",
			tools.MetaOriginPeerKind: "direct",
			tools.MetaOriginLocalKey: "386246614:thread:7",
			tools.MetaOriginSenderID: "386246614",
			"first_name":             "Valera",
		},
	}

	if !handleSessionInjectedMessage(context.Background(), msg, deps) {
		t.Fatal("expected injected message to be handled")
	}

	select {
	case req := <-reqCh:
		if req.SessionKey != targetSessionKey {
			t.Fatalf("SessionKey = %q, want %q", req.SessionKey, targetSessionKey)
		}
		if req.Channel != "telegram" {
			t.Fatalf("Channel = %q, want telegram", req.Channel)
		}
		if req.ChatID != "386246614" {
			t.Fatalf("ChatID = %q, want 386246614", req.ChatID)
		}
		if req.LocalKey != "386246614:thread:7" {
			t.Fatalf("LocalKey = %q, want 386246614:thread:7", req.LocalKey)
		}
		if req.UserID != "session-user" {
			t.Fatalf("UserID = %q, want session-user", req.UserID)
		}
		if req.SenderID != "386246614" {
			t.Fatalf("SenderID = %q, want 386246614", req.SenderID)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for scheduled request")
	}

	readCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, ok := msgBus.SubscribeOutbound(readCtx)
	if !ok {
		t.Fatal("expected outbound message")
	}
	if out.Channel != "telegram" {
		t.Fatalf("outbound channel = %q, want telegram", out.Channel)
	}
	if out.ChatID != "386246614" {
		t.Fatalf("outbound chatID = %q, want 386246614", out.ChatID)
	}
	if out.Content != "ack from target" {
		t.Fatalf("outbound content = %q, want ack from target", out.Content)
	}
	if out.Metadata[tools.MetaMessageThreadID] != "7" {
		t.Fatalf("thread metadata = %q, want 7", out.Metadata[tools.MetaMessageThreadID])
	}
}
