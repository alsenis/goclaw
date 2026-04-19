package telegram

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/google/uuid"
	"github.com/mymmrac/telego"
	tu "github.com/mymmrac/telego/telegoutil"

	"github.com/nextlevelbuilder/goclaw/internal/bus"
	"github.com/nextlevelbuilder/goclaw/internal/channels"
	"github.com/nextlevelbuilder/goclaw/internal/store"
)

// resolveAgentUUID looks up the agent UUID from the channel's agent key.
// Returns uuid.Nil if the agent key is empty or not found.
func (c *Channel) resolveAgentUUID(ctx context.Context) (uuid.UUID, error) {
	key := c.AgentID()
	if key == "" {
		return uuid.Nil, fmt.Errorf("no agent key configured")
	}

	// Try direct UUID parse first (future-proofing).
	if id, err := uuid.Parse(key); err == nil {
		return id, nil
	}

	// Inject tenant scope so the store can filter by tenant_id.
	ctx = store.WithTenantID(ctx, c.TenantID())
	agent, err := c.agentStore.GetByKey(ctx, key)
	if err != nil {
		return uuid.Nil, fmt.Errorf("agent %q not found: %w", key, err)
	}
	return agent.ID, nil
}

// handleBotCommand checks if the message is a known bot command and handles it.
// Returns true if the message was handled as a command.
func (c *Channel) handleBotCommand(ctx context.Context, message *telego.Message, chatID int64, chatIDStr, localKey, text, senderID string, isGroup, isForum bool, messageThreadID int) bool {
	if len(text) == 0 || text[0] != '/' {
		return false
	}

	// Extract command (strip @botname suffix if present)
	cmd := strings.SplitN(text, " ", 2)[0]
	cmd = strings.ToLower(cmd)

	// In groups, ignore commands addressed to other bots (e.g. /help@other_bot)
	if isGroup {
		if parts := strings.SplitN(cmd, "@", 2); len(parts) == 2 {
			if !strings.EqualFold(parts[1], c.bot.Username()) {
				return false
			}
		}
	}

	cmd = strings.SplitN(cmd, "@", 2)[0]

	// Inject tenant scope so all command handlers have tenant_id in context.
	ctx = store.WithTenantID(ctx, c.TenantID())

	chatIDObj := tu.ID(chatID)

	// Helper: set MessageThreadID on outgoing messages for forum topics.
	// TS ref: buildTelegramThreadParams() — General topic (1) must be omitted.
	setThread := func(msg *telego.SendMessageParams) {
		sendThreadID := resolveThreadIDForSend(messageThreadID)
		if sendThreadID > 0 {
			msg.MessageThreadID = sendThreadID
		}
	}
	send := func(text string) {
		msg := tu.Message(chatIDObj, text)
		setThread(msg)
		if _, err := c.bot.SendMessage(ctx, msg); err != nil {
			slog.Warn("telegram: failed to send command reply", "command", cmd, "chat_id", chatID, "error", err)
		}
	}

	controlSessionKey := c.controlSessionKey(chatIDStr, localKey, isGroup)
	selectedCodexThreadID, selectedCodexThread := c.selectedCodexThread(ctx, controlSessionKey)
	if selectedCodexThreadID != "" && selectedCodexThread == nil {
		if err := c.clearSelectedCodexThreadID(ctx, controlSessionKey); err != nil {
			slog.Warn("telegram: failed to clear stale selected codex thread", "thread_id", selectedCodexThreadID, "error", err)
		}
		selectedCodexThreadID = ""
	}
	selectedSessionKey, selectedSessionData := c.selectedSessionData(ctx, controlSessionKey)
	if selectedSessionKey != "" && selectedSessionData == nil {
		if err := c.clearSelectedSessionKey(ctx, controlSessionKey); err != nil {
			slog.Warn("telegram: failed to clear stale selected session", "session", selectedSessionKey, "error", err)
		}
		selectedSessionKey = ""
	}

	switch cmd {
	case "/start":
		// Don't intercept /start — let it pass through to agent loop.
		return false

	case "/help":
		helpText := "Available commands:\n" +
			"/start — Start chatting with the bot\n" +
			"/help — Show this help message\n" +
			"/stop — Stop current running task\n" +
			"/stopall — Stop all running tasks\n" +
			"/reset — Reset conversation history\n" +
			"/status — Show bot status\n" +
			"/sessions — List recent GoClaw sessions\n" +
			"/session <n|key|label> — Select a GoClaw session in DM\n" +
			"/session clear — Stop routing commands to the selected GoClaw session\n" +
			"/codex_sessions — List recent native Codex sessions\n" +
			"/codex_session <n|id|title> — Select a native Codex session in DM\n" +
			"/codex_session clear — Stop routing DM text to the selected Codex session\n" +
			"/codex_status — Show selected native Codex session status\n" +
			"/codex_stop — Stop the selected native Codex session\n" +
			"/codex_stopall — Stop all active native Codex sessions\n" +
			"/reactions — Show reaction emoji legend\n" +
			"/tasks — List team tasks\n" +
			"/task_detail <id> — View task detail\n" +
			"/subagents — List subagent tasks\n" +
			"/subagent <id> — View subagent task detail\n" +
			"/writers — List file writers for this group\n" +
			"/addwriter — Add a file writer (reply to their message)\n" +
			"/removewriter — Remove a file writer (reply to their message)\n" +
			"\nJust send a message to chat with the AI."
		send(helpText)
		return true

	case "/reset":
		// In group chats, only file writers can reset conversation history.
		if isGroup && c.configPermStore != nil {
			agentID, err := c.resolveAgentUUID(ctx)
			if err == nil {
				groupID := fmt.Sprintf("group:%s:%s", c.Name(), chatIDStr)
				senderNumericID := strings.SplitN(senderID, "|", 2)[0]
				isWriter, err := c.configPermStore.CheckPermission(ctx, agentID, groupID, store.ConfigTypeFileWriter, senderNumericID)
				if err != nil {
					slog.Warn("security.reset_writer_check_failed", "error", err, "sender", senderNumericID)
					// fail-open: allow reset if DB check fails
				} else if !isWriter {
					msg := tu.Message(chatIDObj, "Only file writers can reset conversation history in this group.")
					setThread(msg)
					c.bot.SendMessage(ctx, msg)
					return true
				}
			}
		}

		// Fix: use correct PeerKind so the gateway consumer builds the right session key.
		peerKind := "direct"
		if isGroup {
			peerKind = "group"
		}
		c.Bus().PublishInbound(bus.InboundMessage{
			Channel:    c.Name(),
			SenderID:   senderID,
			ChatID:     chatIDStr,
			Content:    "/reset",
			SessionKey: selectedSessionKey,
			PeerKind:   peerKind,
			AgentID:    c.AgentID(),
			UserID:     strings.SplitN(senderID, "|", 2)[0],
			TenantID:   c.TenantID(),
			Metadata: map[string]string{
				"command":           "reset",
				"local_key":         localKey,
				"is_forum":          fmt.Sprintf("%t", isForum),
				"message_thread_id": fmt.Sprintf("%d", messageThreadID),
			},
		})
		send("Conversation history has been reset.")
		return true

	case "/stop":
		peerKind := "direct"
		if isGroup {
			peerKind = "group"
		}
		c.Bus().PublishInbound(bus.InboundMessage{
			Channel:    c.Name(),
			SenderID:   senderID,
			ChatID:     chatIDStr,
			Content:    "/stop",
			SessionKey: selectedSessionKey,
			PeerKind:   peerKind,
			AgentID:    c.AgentID(),
			UserID:     strings.SplitN(senderID, "|", 2)[0],
			TenantID:   c.TenantID(),
			Metadata: map[string]string{
				"command":           "stop",
				"local_key":         localKey,
				"is_forum":          fmt.Sprintf("%t", isForum),
				"message_thread_id": fmt.Sprintf("%d", messageThreadID),
			},
		})
		// Feedback is sent by the consumer after cancel result is known.
		return true

	case "/stopall":
		peerKind := "direct"
		if isGroup {
			peerKind = "group"
		}
		c.Bus().PublishInbound(bus.InboundMessage{
			Channel:    c.Name(),
			SenderID:   senderID,
			ChatID:     chatIDStr,
			Content:    "/stopall",
			SessionKey: selectedSessionKey,
			PeerKind:   peerKind,
			AgentID:    c.AgentID(),
			UserID:     strings.SplitN(senderID, "|", 2)[0],
			TenantID:   c.TenantID(),
			Metadata: map[string]string{
				"command":           "stopall",
				"local_key":         localKey,
				"is_forum":          fmt.Sprintf("%t", isForum),
				"message_thread_id": fmt.Sprintf("%d", messageThreadID),
			},
		})
		// Feedback is sent by the consumer after cancel result is known.
		return true

	case "/status":
		if !c.sessionControlEnabled() {
			send(fmt.Sprintf("Bot status: Running\nChannel: Telegram\nBot: @%s", c.bot.Username()))
			return true
		}
		statusKey := controlSessionKey
		statusData := c.sessionStore.Get(ctx, statusKey)
		scopeLabel := "Control session"
		if selectedSessionKey != "" {
			statusKey = selectedSessionKey
			statusData = selectedSessionData
			scopeLabel = "Selected session"
		}
		lines := []string{
			fmt.Sprintf("Bot: @%s", c.bot.Username()),
			fmt.Sprintf("Channel: %s", c.Name()),
			fmt.Sprintf("Control session: %s", controlSessionKey),
		}
		if selectedSessionKey != "" {
			lines = append(lines, fmt.Sprintf("Selected session: %s", selectedSessionKey))
		} else {
			lines = append(lines, "Selected session: none")
		}
		active := c.sessionActivity != nil && c.sessionActivity.IsSessionActive(statusKey)
		lines = append(lines, fmt.Sprintf("%s state: %s", scopeLabel, sessionStateLabel(active)))
		if statusData != nil {
			if statusData.Label != "" {
				lines = append(lines, fmt.Sprintf("Label: %s", statusData.Label))
			}
			if statusData.Channel != "" {
				lines = append(lines, fmt.Sprintf("Session channel: %s", statusData.Channel))
			}
			lines = append(lines, fmt.Sprintf("Messages: %d", len(statusData.Messages)))
			lines = append(lines, fmt.Sprintf("Tokens: %d input / %d output", statusData.InputTokens, statusData.OutputTokens))
			lines = append(lines, fmt.Sprintf("Compactions: %d", statusData.CompactionCount))
			lines = append(lines, fmt.Sprintf("Updated: %s", sessionUpdatedText(statusData.Updated)))
		}
		if !isGroup {
			lines = append(lines, "Use /sessions and /session <n> to control another session.")
		}
		send(strings.Join(lines, "\n"))
		return true

	case "/sessions":
		if isGroup {
			send("Session control is only available in direct chats.")
			return true
		}
		if !c.sessionControlEnabled() {
			send("Session control is not available on this channel.")
			return true
		}
		sessionsList := c.selectableSessions(ctx, controlSessionKey)
		if len(sessionsList) == 0 {
			send("No switchable sessions found.")
			return true
		}
		var lines []string
		lines = append(lines, "Recent sessions:")
		for idx, info := range sessionsList {
			marker := " "
			if info.Key == selectedSessionKey {
				marker = "*"
			}
			active := c.sessionActivity != nil && c.sessionActivity.IsSessionActive(info.Key)
			lines = append(lines, fmt.Sprintf("%s%d. [%s] %s", marker, idx+1, sessionStateLabel(active), sessionDisplayName(info)))
			lines = append(lines, fmt.Sprintf("   %s", sessionScopeText(info.Key)))
			lines = append(lines, fmt.Sprintf("   updated %s", sessionUpdatedText(info.Updated)))
		}
		lines = append(lines, "Use /session <number|key|label> to switch.")
		send(strings.Join(lines, "\n"))
		return true

	case "/session":
		if isGroup {
			send("Session control is only available in direct chats.")
			return true
		}
		if !c.sessionControlEnabled() {
			send("Session control is not available on this channel.")
			return true
		}
		parts := strings.SplitN(strings.TrimSpace(text), " ", 2)
		if len(parts) < 2 || strings.TrimSpace(parts[1]) == "" {
			if selectedSessionKey == "" {
				send("No session selected. Use /sessions to choose one.")
				return true
			}
			send(fmt.Sprintf("Selected session:\n%s", selectedSessionKey))
			return true
		}
		selector := strings.TrimSpace(parts[1])
		switch strings.ToLower(selector) {
		case "clear", "off", "none":
			if err := c.clearSelectedSessionKey(ctx, controlSessionKey); err != nil {
				slog.Warn("telegram: failed to clear selected session", "error", err)
				send("Failed to clear selected session.")
				return true
			}
			send("Selected session cleared. New messages will use this Telegram chat again.")
			return true
		}
		selected, err := c.resolveSessionSelection(ctx, controlSessionKey, selector)
		if err != nil {
			send(err.Error())
			return true
		}
		if selected.Key == controlSessionKey {
			send("Cannot select the current control chat as a target session.")
			return true
		}
		if err := c.setSelectedSessionKey(ctx, controlSessionKey, selected.Key); err != nil {
			slog.Warn("telegram: failed to save selected session", "session", selected.Key, "error", err)
			send("Failed to select session.")
			return true
		}
		send(fmt.Sprintf("Selected session: %s\n%s", sessionDisplayName(*selected), selected.Key))
		return true

	case "/codex_status":
		if isGroup {
			send("Codex session control is only available in direct chats.")
			return true
		}
		if !c.codexSessionControlEnabled() {
			send("Native Codex control is not available on this channel.")
			return true
		}
		lines := []string{
			fmt.Sprintf("Bot: @%s", c.bot.Username()),
			fmt.Sprintf("Channel: %s", c.Name()),
			fmt.Sprintf("Control session: %s", controlSessionKey),
		}
		if selectedCodexThreadID == "" {
			lines = append(lines, "Selected Codex session: none")
		} else {
			lines = append(lines, fmt.Sprintf("Selected Codex session: %s", selectedCodexThreadID))
			if selectedCodexThread != nil {
				lines = append(lines, fmt.Sprintf("Codex state: %s", selectedCodexThread.State))
				if selectedCodexThread.Title != "" {
					lines = append(lines, fmt.Sprintf("Title: %s", selectedCodexThread.Title))
				}
				if selectedCodexThread.CWD != "" {
					lines = append(lines, fmt.Sprintf("CWD: %s", selectedCodexThread.CWD))
				}
				if selectedCodexThread.Model != "" {
					lines = append(lines, fmt.Sprintf("Model: %s", selectedCodexThread.Model))
				}
				if selectedCodexThread.ReasoningEffort != "" {
					lines = append(lines, fmt.Sprintf("Reasoning: %s", selectedCodexThread.ReasoningEffort))
				}
				lines = append(lines, fmt.Sprintf("Updated: %s", sessionUpdatedText(selectedCodexThread.UpdatedAt)))
				if !selectedCodexThread.LastLogAt.IsZero() {
					lines = append(lines, fmt.Sprintf("Last activity: %s", sessionUpdatedText(selectedCodexThread.LastLogAt)))
				}
			}
		}
		lines = append(lines, "Use /codex_sessions and /codex_session <n> to control another native Codex session.")
		send(strings.Join(lines, "\n"))
		return true

	case "/codex_sessions":
		if isGroup {
			send("Codex session control is only available in direct chats.")
			return true
		}
		if !c.codexSessionControlEnabled() {
			send("Native Codex control is not available on this channel.")
			return true
		}
		threads, err := c.codexThreads(ctx)
		if err != nil {
			send(err.Error())
			return true
		}
		if len(threads) == 0 {
			send("No native Codex sessions found.")
			return true
		}
		var lines []string
		lines = append(lines, "Recent Codex sessions:")
		for idx, thread := range threads {
			marker := " "
			if thread.ID == selectedCodexThreadID {
				marker = "*"
			}
			title := thread.Title
			if title == "" {
				title = thread.ID
			}
			title = channels.Truncate(strings.TrimSpace(title), 96)
			lines = append(lines, fmt.Sprintf("%s%d. [%s] %s", marker, idx+1, thread.State, title))
			if thread.CWD != "" {
				lines = append(lines, fmt.Sprintf("   %s", channels.Truncate(strings.TrimSpace(thread.CWD), 96)))
			}
			lines = append(lines, fmt.Sprintf("   %s", thread.ID))
			lines = append(lines, fmt.Sprintf("   updated %s", sessionUpdatedText(thread.UpdatedAt)))
		}
		lines = append(lines, "Use /codex_session <number|id|title> to switch.")
		send(strings.Join(lines, "\n"))
		return true

	case "/codex_session":
		if isGroup {
			send("Codex session control is only available in direct chats.")
			return true
		}
		if !c.codexSessionControlEnabled() {
			send("Native Codex control is not available on this channel.")
			return true
		}
		parts := strings.SplitN(strings.TrimSpace(text), " ", 2)
		if len(parts) < 2 || strings.TrimSpace(parts[1]) == "" {
			if selectedCodexThreadID == "" {
				send("No Codex session selected. Use /codex_sessions to choose one.")
				return true
			}
			send(fmt.Sprintf("Selected Codex session:\n%s", selectedCodexThreadID))
			return true
		}
		selector := strings.TrimSpace(parts[1])
		switch strings.ToLower(selector) {
		case "clear", "off", "none":
			if err := c.clearSelectedCodexThreadID(ctx, controlSessionKey); err != nil {
				slog.Warn("telegram: failed to clear selected codex thread", "error", err)
				send("Failed to clear selected Codex session.")
				return true
			}
			send("Selected Codex session cleared. New messages will use this Telegram chat again.")
			return true
		}
		selected, err := c.resolveCodexThreadSelection(ctx, selector)
		if err != nil {
			send(err.Error())
			return true
		}
		if err := c.setSelectedCodexThreadID(ctx, controlSessionKey, selected.ID); err != nil {
			slog.Warn("telegram: failed to save selected codex thread", "thread_id", selected.ID, "error", err)
			send("Failed to select Codex session.")
			return true
		}
		title := selected.Title
		if title == "" {
			title = selected.ID
		}
		send(fmt.Sprintf("Selected Codex session: %s\n%s", title, selected.ID))
		return true

	case "/codex_stop":
		if isGroup {
			send("Codex session control is only available in direct chats.")
			return true
		}
		if !c.codexSessionControlEnabled() {
			send("Native Codex control is not available on this channel.")
			return true
		}
		if selectedCodexThreadID == "" {
			send("No Codex session selected. Use /codex_sessions to choose one.")
			return true
		}
		result, err := c.codexControl.CancelThread(ctx, selectedCodexThreadID)
		if err != nil {
			send(err.Error())
			return true
		}
		if result.Canceled > 0 {
			send(fmt.Sprintf("Canceled active Codex run for %s.", selectedCodexThreadID))
		} else {
			send("No active Codex run is associated with the selected session.")
		}
		return true

	case "/codex_stopall":
		if isGroup {
			send("Codex session control is only available in direct chats.")
			return true
		}
		if !c.codexSessionControlEnabled() {
			send("Native Codex control is not available on this channel.")
			return true
		}
		result, err := c.codexControl.CancelAll(ctx)
		if err != nil {
			send(err.Error())
			return true
		}
		if result.Canceled == 0 {
			send("No active native Codex runs found.")
		} else {
			send(fmt.Sprintf("Canceled %d active native Codex run(s).", result.Canceled))
		}
		return true

	case "/tasks":
		c.handleTasksList(ctx, chatID, isGroup, setThread)
		return true

	case "/task_detail":
		c.handleTaskDetail(ctx, chatID, text, isGroup, setThread)
		return true

	case "/subagents":
		c.handleSubagentsList(ctx, chatID, isGroup, setThread)
		return true

	case "/subagent":
		c.handleSubagentDetail(ctx, chatID, text, isGroup, setThread)
		return true

	case "/addwriter":
		c.handleWriterCommand(ctx, message, chatID, chatIDStr, senderID, isGroup, setThread, "add")
		return true

	case "/removewriter":
		c.handleWriterCommand(ctx, message, chatID, chatIDStr, senderID, isGroup, setThread, "remove")
		return true

	case "/writers":
		c.handleListWriters(ctx, chatID, chatIDStr, isGroup, setThread)
		return true

	case "/reactions":
		var lines strings.Builder
		for _, r := range reactionLegend {
			lines.WriteString(fmt.Sprintf("%s  %s\n", r.Emoji, r.Desc))
		}
		reactText := fmt.Sprintf("<b>Reaction Emoji Legend</b>\n\n<pre>%s</pre>\nReaction level: <b>%s</b>", lines.String(), c.config.ReactionLevel)
		msg := tu.Message(chatIDObj, reactText)
		msg.ParseMode = telego.ModeHTML
		setThread(msg)
		c.bot.SendMessage(ctx, msg)
		return true
	}

	return false
}
