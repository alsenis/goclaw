package telegram

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/nextlevelbuilder/goclaw/internal/bus"
)

func (c *Channel) handleSelectedCodexThreadMessage(ctx context.Context, controlSessionKey, localKey, prompt string, mediaFiles []bus.MediaFile) bool {
	if !c.codexSessionControlEnabled() {
		return false
	}

	threadID, thread := c.selectedCodexThread(ctx, controlSessionKey)
	if threadID == "" {
		return false
	}

	if thread == nil {
		if err := c.clearSelectedCodexThreadID(ctx, controlSessionKey); err != nil {
			slog.Warn("telegram: failed to clear stale selected codex thread", "thread_id", threadID, "error", err)
		}
		c.sendCodexThreadControlMessage(ctx, localKey, "Selected Codex session no longer exists. Selection cleared; use /codex_sessions to choose another session.")
		return true
	}

	if len(mediaFiles) > 0 {
		c.sendCodexThreadControlMessage(ctx, localKey, "Media input is not yet supported for native Codex sessions via Telegram. Send text only.")
		return true
	}

	result, err := c.codexControl.ResumeThread(ctx, threadID, prompt)
	if err != nil {
		c.sendCodexThreadControlMessage(ctx, localKey, fmt.Sprintf("Failed to send message to Codex session %s: %s", threadID, err.Error()))
		return true
	}

	reply := strings.TrimSpace(result.Output)
	if reply == "" {
		reply = "Codex session accepted the message, but returned no text."
	}
	c.sendCodexThreadControlMessage(ctx, localKey, reply)
	return true
}

func (c *Channel) sendCodexThreadControlMessage(ctx context.Context, localKey, content string) {
	if err := c.Send(ctx, bus.OutboundMessage{
		Channel: c.Name(),
		ChatID:  localKey,
		Content: content,
		Metadata: map[string]string{
			"local_key": localKey,
		},
	}); err != nil {
		slog.Warn("telegram: failed to send Codex control reply", "local_key", localKey, "error", err)
	}
}
