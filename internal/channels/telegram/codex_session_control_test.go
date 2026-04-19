package telegram

import (
	"context"
	"testing"
	"time"

	"github.com/nextlevelbuilder/goclaw/internal/channels"
	"github.com/nextlevelbuilder/goclaw/internal/codexcontrol"
)

func TestResolveCodexThreadSelection_ByIndexAndPersist(t *testing.T) {
	threads := []codexcontrol.ThreadInfo{
		{ID: "019d80fc-f01e-7230-aeb2-c0b9bf223012", Title: "First thread"},
		{ID: "019d80fc-f01e-7230-aeb2-c0b9bf223013", Title: "Second thread"},
	}

	selected, err := resolveCodexThreadSelection(threads, "2")
	if err != nil {
		t.Fatalf("resolveCodexThreadSelection() error: %v", err)
	}
	if selected.ID != threads[1].ID {
		t.Fatalf("selected ID = %q, want %q", selected.ID, threads[1].ID)
	}

	ss := newTelegramSessionControlStore()
	ch := &Channel{BaseChannel: channels.NewBaseChannel("telegram", nil, nil), sessionStore: ss}
	controlKey := "agent:default:telegram:direct:231984513"
	if err := ch.setSelectedCodexThreadID(context.Background(), controlKey, selected.ID); err != nil {
		t.Fatalf("setSelectedCodexThreadID() error: %v", err)
	}
	if got := ch.selectedCodexThreadID(context.Background(), controlKey); got != selected.ID {
		t.Fatalf("selectedCodexThreadID = %q, want %q", got, selected.ID)
	}
}

func TestResolveCodexThreadSelection_ByExactTitle(t *testing.T) {
	threads := []codexcontrol.ThreadInfo{
		{ID: "thread-1", Title: "Investigate prod incident"},
		{ID: "thread-2", Title: "Upgrade dependency"},
	}

	selected, err := resolveCodexThreadSelection(threads, "Upgrade dependency")
	if err != nil {
		t.Fatalf("resolveCodexThreadSelection() error: %v", err)
	}
	if selected.ID != "thread-2" {
		t.Fatalf("selected ID = %q, want thread-2", selected.ID)
	}
}

func TestResolveCodexThreadSelection_AmbiguousPrefix(t *testing.T) {
	threads := []codexcontrol.ThreadInfo{
		{ID: "019d80fc-f01e-7230-aeb2-c0b9bf223012", UpdatedAt: time.Now()},
		{ID: "019d80fc-f01e-7230-aeb2-c0b9bf223013", UpdatedAt: time.Now()},
	}

	if _, err := resolveCodexThreadSelection(threads, "019d80fc-f01e-7230-aeb2-c0b9bf2230"); err == nil {
		t.Fatal("resolveCodexThreadSelection() error = nil, want ambiguous selector error")
	}
}
