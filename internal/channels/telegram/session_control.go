package telegram

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/nextlevelbuilder/goclaw/internal/sessions"
	"github.com/nextlevelbuilder/goclaw/internal/store"
	"github.com/nextlevelbuilder/goclaw/internal/tools"
)

const telegramControlTargetSessionMeta = "telegram_control_target_session"

func (c *Channel) sessionControlEnabled() bool {
	return c.sessionStore != nil
}

func (c *Channel) sessionControlAgentKey() string {
	if agentKey := strings.TrimSpace(c.AgentID()); agentKey != "" {
		return agentKey
	}
	return "default"
}

func (c *Channel) controlSessionKey(chatID, localKey string, isGroup bool) string {
	agentKey := c.sessionControlAgentKey()
	sessionKey := sessions.BuildScopedSessionKey(agentKey, c.Name(), sessions.PeerKindFromGroup(isGroup), chatID)
	if idx := strings.Index(localKey, ":topic:"); idx > 0 && isGroup {
		var topicID int
		fmt.Sscanf(localKey[idx+7:], "%d", &topicID)
		if topicID > 0 {
			return sessions.BuildGroupTopicSessionKey(agentKey, c.Name(), chatID, topicID)
		}
	}
	if idx := strings.Index(localKey, ":thread:"); idx > 0 && !isGroup {
		var threadID int
		fmt.Sscanf(localKey[idx+8:], "%d", &threadID)
		if threadID > 0 {
			return sessions.BuildDMThreadSessionKey(agentKey, c.Name(), chatID, threadID)
		}
	}
	return sessionKey
}

func (c *Channel) selectedSessionKey(ctx context.Context, controlSessionKey string) string {
	if c.sessionStore == nil || controlSessionKey == "" {
		return ""
	}
	meta := c.sessionStore.GetSessionMetadata(ctx, controlSessionKey)
	return strings.TrimSpace(meta[telegramControlTargetSessionMeta])
}

func (c *Channel) setSelectedSessionKey(ctx context.Context, controlSessionKey, sessionKey string) error {
	if c.sessionStore == nil {
		return fmt.Errorf("session control is not available")
	}
	c.sessionStore.SetSessionMetadata(ctx, controlSessionKey, map[string]string{
		telegramControlTargetSessionMeta: strings.TrimSpace(sessionKey),
	})
	return c.sessionStore.Save(ctx, controlSessionKey)
}

func (c *Channel) clearSelectedSessionKey(ctx context.Context, controlSessionKey string) error {
	return c.setSelectedSessionKey(ctx, controlSessionKey, "")
}

func (c *Channel) selectableSessions(ctx context.Context, controlSessionKey string) []store.SessionInfo {
	if c.sessionStore == nil {
		return nil
	}
	all := c.sessionStore.List(ctx, c.sessionControlAgentKey())
	out := make([]store.SessionInfo, 0, len(all))
	for _, s := range all {
		if s.Key == "" || s.Key == controlSessionKey {
			continue
		}
		if sessions.IsSubagentSession(s.Key) || sessions.IsCronSession(s.Key) || sessions.IsHeartbeatSession(s.Key) || sessions.IsTeamSession(s.Key) {
			continue
		}
		out = append(out, s)
	}
	return out
}

func (c *Channel) resolveSessionSelection(ctx context.Context, controlSessionKey, raw string) (*store.SessionInfo, error) {
	arg := strings.TrimSpace(raw)
	if arg == "" {
		return nil, fmt.Errorf("session selector is required")
	}

	sessionsList := c.selectableSessions(ctx, controlSessionKey)
	if idx, err := strconv.Atoi(arg); err == nil {
		if idx < 1 || idx > len(sessionsList) {
			return nil, fmt.Errorf("session index %d is out of range", idx)
		}
		selected := sessionsList[idx-1]
		return &selected, nil
	}

	var exact *store.SessionInfo
	var prefixMatches []store.SessionInfo
	for _, candidate := range sessionsList {
		label := sessionDisplayName(candidate)
		switch {
		case candidate.Key == arg:
			exact = &candidate
		case strings.EqualFold(label, arg):
			exact = &candidate
		case strings.HasPrefix(candidate.Key, arg):
			prefixMatches = append(prefixMatches, candidate)
		}
	}
	if exact != nil {
		return exact, nil
	}
	if len(prefixMatches) == 1 {
		selected := prefixMatches[0]
		return &selected, nil
	}
	if len(prefixMatches) > 1 {
		return nil, fmt.Errorf("session selector is ambiguous")
	}
	return nil, fmt.Errorf("session not found")
}

func (c *Channel) selectedSessionData(ctx context.Context, controlSessionKey string) (string, *store.SessionData) {
	targetSessionKey := c.selectedSessionKey(ctx, controlSessionKey)
	if targetSessionKey == "" || c.sessionStore == nil {
		return "", nil
	}
	return targetSessionKey, c.sessionStore.Get(ctx, targetSessionKey)
}

func sessionDisplayName(info store.SessionInfo) string {
	switch {
	case info.Label != "":
		return info.Label
	case info.Metadata[tools.MetaChatTitle] != "":
		return info.Metadata[tools.MetaChatTitle]
	case info.Metadata["display_name"] != "":
		return info.Metadata["display_name"]
	case info.Metadata[tools.MetaUsername] != "":
		return "@" + info.Metadata[tools.MetaUsername]
	default:
		_, rest := sessions.ParseSessionKey(info.Key)
		return rest
	}
}

func sessionScopeText(key string) string {
	_, rest := sessions.ParseSessionKey(key)
	return rest
}

func sessionStateLabel(active bool) string {
	if active {
		return "running"
	}
	return "idle"
}

func sessionUpdatedText(ts time.Time) string {
	if ts.IsZero() {
		return "unknown"
	}
	return ts.Format("2006-01-02 15:04")
}
