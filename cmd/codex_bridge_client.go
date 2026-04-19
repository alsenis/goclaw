package cmd

import (
	"log/slog"
	"os"
	"strings"

	"github.com/nextlevelbuilder/goclaw/internal/codexcontrol"
	"github.com/nextlevelbuilder/goclaw/internal/config"
)

func resolveCodexBridgeClientFromEnv() *codexcontrol.Client {
	baseURL := strings.TrimSpace(os.Getenv("GOCLAW_CODEX_BRIDGE_URL"))
	if baseURL == "" {
		return nil
	}
	client, err := codexcontrol.NewClient(config.DockerLocalhost(baseURL), os.Getenv("GOCLAW_CODEX_BRIDGE_TOKEN"), nil)
	if err != nil {
		slog.Warn("codex bridge disabled: invalid client config", "error", err)
		return nil
	}
	return client
}
