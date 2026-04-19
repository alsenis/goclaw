package cmd

import (
	"context"
	"errors"
	"log/slog"

	"github.com/google/uuid"

	"github.com/nextlevelbuilder/goclaw/internal/agent"
	"github.com/nextlevelbuilder/goclaw/internal/bus"
	"github.com/nextlevelbuilder/goclaw/internal/channels/telegram/voiceguard"
	"github.com/nextlevelbuilder/goclaw/internal/scheduler"
	"github.com/nextlevelbuilder/goclaw/internal/tools"
)

type scheduledRunContext struct {
	AgentKey          string
	Channel           string
	ChatID            string
	SessionKey        string
	RunID             string
	PeerKind          string
	InboundContent    string
	Metadata          map[string]string
	BlockReplyEnabled bool
	TenantID          uuid.UUID
	AgentUUID         uuid.UUID
	AgentOtherConfig  []byte
}

func dispatchScheduledOutcome(
	ctx context.Context,
	deps *ConsumerDeps,
	outCh <-chan scheduler.RunOutcome,
	ptd *tools.PendingTeamDispatch,
	run scheduledRunContext,
) {
	go func() {
		outcome := <-outCh

		// Release team create lock — tasks already visible in DB, other goroutines can list.
		if ptd != nil {
			ptd.ReleaseTeamLock()
		}

		// Post-turn: dispatch pending team tasks created during this turn.
		if deps.PostTurn != nil && ptd != nil {
			for teamID, taskIDs := range ptd.Drain() {
				if err := deps.PostTurn.ProcessPendingTasks(ctx, teamID, taskIDs); err != nil {
					slog.Warn("post_turn: failed", "team_id", teamID, "error", err)
				}
			}
		}

		// Clean up run tracking (in case HandleAgentEvent didn't fire for terminal events)
		if deps.ChannelMgr != nil {
			deps.ChannelMgr.UnregisterRun(run.RunID)
		}

		if outcome.Err != nil {
			// Don't send error for cancelled runs (/stop command) —
			// publish empty outbound to clean up thinking/typing indicators.
			if errors.Is(outcome.Err, context.Canceled) {
				slog.Info("inbound: run cancelled", "channel", run.Channel, "session", run.SessionKey)
				deps.MsgBus.PublishOutbound(bus.OutboundMessage{
					Channel:  run.Channel,
					ChatID:   run.ChatID,
					Content:  "",
					Metadata: run.Metadata,
					TenantID: run.TenantID,
					AgentID:  run.AgentUUID,
				})
				return
			}
			slog.Error("inbound: agent run failed", "error", outcome.Err, "channel", run.Channel)
			// Suppress technical error text on public-facing channels (FB, Telegram, etc.)
			// Empty Content still triggers placeholder/typing cleanup downstream.
			errContent := formatAgentError(outcome.Err)
			if deps.ChannelMgr != nil {
				if ct := deps.ChannelMgr.ChannelTypeForName(run.Channel); isExternalChannel(ct) {
					slog.Info("inbound: suppressed error for external channel", "channel", run.Channel, "type", ct)
					errContent = ""
				}
			}
			deps.MsgBus.PublishOutbound(bus.OutboundMessage{
				Channel:  run.Channel,
				ChatID:   run.ChatID,
				Content:  errContent,
				Metadata: run.Metadata,
				TenantID: run.TenantID,
				AgentID:  run.AgentUUID,
			})
			return
		}

		// Suppress empty/NO_REPLY responses (matching TS normalize-reply.ts).
		// Still publish an empty outbound so channels can clean up placeholder/thinking indicators.
		if outcome.Result.Content == "" || agent.IsSilentReply(outcome.Result.Content) {
			slog.Info("inbound: suppressed silent/empty reply",
				"channel", run.Channel,
				"chat_id", run.ChatID,
				"session", run.SessionKey,
			)
			deps.MsgBus.PublishOutbound(bus.OutboundMessage{
				Channel:  run.Channel,
				ChatID:   run.ChatID,
				Content:  "",
				Metadata: run.Metadata,
				TenantID: run.TenantID,
				AgentID:  run.AgentUUID,
			})
			return
		}

		// Dedup: if block replies were delivered and the final content matches the last
		// block reply, suppress the final message to avoid duplicate delivery.
		// Only applies when blockReply is enabled (otherwise nothing was delivered).
		if run.BlockReplyEnabled && outcome.Result.BlockReplies > 0 && outcome.Result.Content == outcome.Result.LastBlockReply && len(outcome.Result.Media) == 0 {
			slog.Debug("inbound: dedup final message (matches last block reply)",
				"channel", run.Channel, "run_id", run.RunID)
			deps.MsgBus.PublishOutbound(bus.OutboundMessage{
				Channel:  run.Channel,
				ChatID:   run.ChatID,
				Content:  "",
				Metadata: run.Metadata,
				TenantID: run.TenantID,
				AgentID:  run.AgentUUID,
			})
			return
		}

		// Sanitize voice agent replies: replace technical errors with user-friendly fallback.
		replyContent := voiceguard.SanitizeReply(
			deps.Cfg.Channels.Telegram.VoiceAgentID, run.AgentKey,
			run.Channel, run.PeerKind, run.InboundContent, outcome.Result.Content,
			deps.Cfg.Channels.Telegram.AudioGuardFallbackTranscript,
			deps.Cfg.Channels.Telegram.AudioGuardFallbackNoTranscript,
			deps.Cfg.Channels.Telegram.AudioGuardErrorMarkers,
		)

		// Publish response back to the channel
		outMsg := bus.OutboundMessage{
			Channel:          run.Channel,
			ChatID:           run.ChatID,
			Content:          replyContent,
			Metadata:         run.Metadata,
			TenantID:         run.TenantID,
			AgentID:          run.AgentUUID,
			AgentOtherConfig: run.AgentOtherConfig,
		}

		appendMediaToOutbound(&outMsg, outcome.Result.Media)

		deps.MsgBus.PublishOutbound(outMsg)

		// Auto-set followup when lead agent replies on a real channel with in_progress tasks.
		if deps.TeamStore != nil && run.Channel != tools.ChannelSystem && run.Channel != tools.ChannelTeammate && run.Channel != tools.ChannelDashboard {
			go autoSetFollowup(ctx, deps.TeamStore, deps.AgentStore, run.AgentKey, run.Channel, run.ChatID, replyContent)
		}
	}()
}
