package codexcontrol

import "time"

const (
	ThreadStateIdle    = "idle"
	ThreadStateRunning = "running"
)

type ThreadInfo struct {
	ID              string    `json:"id"`
	Title           string    `json:"title"`
	CWD             string    `json:"cwd,omitempty"`
	UpdatedAt       time.Time `json:"updated_at"`
	Archived        bool      `json:"archived"`
	Source          string    `json:"source,omitempty"`
	ModelProvider   string    `json:"model_provider,omitempty"`
	Model           string    `json:"model,omitempty"`
	ReasoningEffort string    `json:"reasoning_effort,omitempty"`
	State           string    `json:"state"`
	LastProcessUUID string    `json:"last_process_uuid,omitempty"`
	LastLogAt       time.Time `json:"last_log_at,omitempty"`
	BridgeManaged   bool      `json:"bridge_managed"`
}

type ResumeRequest struct {
	Prompt string `json:"prompt"`
}

type ResumeResult struct {
	ThreadID          string `json:"thread_id"`
	Output            string `json:"output"`
	InputTokens       int    `json:"input_tokens"`
	CachedInputTokens int    `json:"cached_input_tokens"`
	OutputTokens      int    `json:"output_tokens"`
}

type CancelResult struct {
	Canceled int `json:"canceled"`
}
