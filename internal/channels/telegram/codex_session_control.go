package telegram

import (
	"context"
	"fmt"
	"strings"

	"github.com/nextlevelbuilder/goclaw/internal/codexcontrol"
)

const telegramControlTargetCodexThreadMeta = "telegram_control_target_codex_thread"

func (c *Channel) codexSessionControlEnabled() bool {
	return c.codexControl != nil && c.sessionStore != nil
}

func (c *Channel) selectedCodexThreadID(ctx context.Context, controlSessionKey string) string {
	if c.sessionStore == nil || controlSessionKey == "" {
		return ""
	}
	meta := c.sessionStore.GetSessionMetadata(ctx, controlSessionKey)
	return strings.TrimSpace(meta[telegramControlTargetCodexThreadMeta])
}

func (c *Channel) setSelectedCodexThreadID(ctx context.Context, controlSessionKey, threadID string) error {
	if c.sessionStore == nil {
		return fmt.Errorf("codex control is not available")
	}
	c.sessionStore.SetSessionMetadata(ctx, controlSessionKey, map[string]string{
		telegramControlTargetCodexThreadMeta: strings.TrimSpace(threadID),
	})
	return c.sessionStore.Save(ctx, controlSessionKey)
}

func (c *Channel) clearSelectedCodexThreadID(ctx context.Context, controlSessionKey string) error {
	return c.setSelectedCodexThreadID(ctx, controlSessionKey, "")
}

func (c *Channel) selectedCodexThread(ctx context.Context, controlSessionKey string) (string, *codexcontrol.ThreadInfo) {
	threadID := c.selectedCodexThreadID(ctx, controlSessionKey)
	if threadID == "" || c.codexControl == nil {
		return "", nil
	}
	thread, err := c.codexControl.GetThread(ctx, threadID)
	if err != nil {
		return threadID, nil
	}
	return threadID, thread
}

func (c *Channel) codexThreads(ctx context.Context) ([]codexcontrol.ThreadInfo, error) {
	if c.codexControl == nil {
		return nil, fmt.Errorf("codex control is not available")
	}
	return c.codexControl.ListThreads(ctx, 20)
}

func (c *Channel) resolveCodexThreadSelection(ctx context.Context, raw string) (*codexcontrol.ThreadInfo, error) {
	arg := strings.TrimSpace(raw)
	if arg == "" {
		return nil, fmt.Errorf("thread selector is required")
	}
	threads, err := c.codexThreads(ctx)
	if err != nil {
		return nil, err
	}
	return resolveCodexThreadSelection(threads, arg)
}

func resolveCodexThreadSelection(threads []codexcontrol.ThreadInfo, selector string) (*codexcontrol.ThreadInfo, error) {
	selector = strings.TrimSpace(selector)
	if selector == "" {
		return nil, fmt.Errorf("thread selector is required")
	}
	if idx := parsePositiveInt(selector); idx > 0 {
		if idx > len(threads) {
			return nil, fmt.Errorf("thread index %d is out of range", idx)
		}
		selected := threads[idx-1]
		return &selected, nil
	}

	var exact *codexcontrol.ThreadInfo
	var prefixMatches []codexcontrol.ThreadInfo
	for _, thread := range threads {
		switch {
		case thread.ID == selector:
			exact = &thread
		case strings.EqualFold(thread.Title, selector):
			exact = &thread
		case strings.HasPrefix(thread.ID, selector):
			prefixMatches = append(prefixMatches, thread)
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
		return nil, fmt.Errorf("thread selector is ambiguous")
	}
	return nil, fmt.Errorf("codex thread not found")
}

func parsePositiveInt(raw string) int {
	n := 0
	for _, ch := range raw {
		if ch < '0' || ch > '9' {
			return 0
		}
		n = n*10 + int(ch-'0')
	}
	return n
}
