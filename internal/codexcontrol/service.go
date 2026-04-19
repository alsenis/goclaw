package codexcontrol

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	_ "modernc.org/sqlite"
)

const recentLogWindow = 20 * time.Second

var (
	ErrThreadNotFound = errors.New("codex thread not found")
	ErrEmptyPrompt    = errors.New("prompt is required")
	ErrAlreadyRunning = errors.New("codex thread is already running")
)

type Service struct {
	codexHome string
	binary    string
	stateDB   *sql.DB
	logsDB    *sql.DB

	mu     sync.Mutex
	active map[string]*activeRun
}

type activeRun struct {
	cmd       *exec.Cmd
	cancel    context.CancelFunc
	startedAt time.Time
}

type threadRow struct {
	ID              string
	Title           string
	CWD             string
	UpdatedMs       int64
	Archived        bool
	Source          string
	ModelProvider   string
	Model           string
	ReasoningEffort string
}

type codexEvent struct {
	Type     string `json:"type"`
	ThreadID string `json:"thread_id,omitempty"`
	Item     *struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"item,omitempty"`
	Usage *struct {
		InputTokens       int `json:"input_tokens"`
		CachedInputTokens int `json:"cached_input_tokens"`
		OutputTokens      int `json:"output_tokens"`
	} `json:"usage,omitempty"`
}

func NewService(codexHome, binary string) (*Service, error) {
	codexHome = strings.TrimSpace(codexHome)
	if codexHome == "" {
		if home, err := os.UserHomeDir(); err == nil {
			codexHome = filepath.Join(home, ".codex")
		}
	}
	if codexHome == "" {
		return nil, fmt.Errorf("codex home is required")
	}
	if binary == "" {
		binary = "codex"
	}

	stateDB, err := openSQLiteReadOnly(filepath.Join(codexHome, "state_5.sqlite"))
	if err != nil {
		return nil, fmt.Errorf("open codex state db: %w", err)
	}
	logsDB, err := openSQLiteReadOnly(filepath.Join(codexHome, "logs_2.sqlite"))
	if err != nil {
		_ = stateDB.Close()
		return nil, fmt.Errorf("open codex logs db: %w", err)
	}

	return &Service{
		codexHome: codexHome,
		binary:    binary,
		stateDB:   stateDB,
		logsDB:    logsDB,
		active:    make(map[string]*activeRun),
	}, nil
}

func (s *Service) Close() error {
	var firstErr error
	if s.stateDB != nil {
		if err := s.stateDB.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if s.logsDB != nil {
		if err := s.logsDB.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (s *Service) ListThreads(ctx context.Context, limit int) ([]ThreadInfo, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := s.stateDB.QueryContext(ctx, `
		SELECT id, title, cwd,
		       COALESCE(NULLIF(updated_at_ms, 0), updated_at * 1000) AS updated_ms,
		       archived, source, model_provider, COALESCE(model, ''), COALESCE(reasoning_effort, '')
		  FROM threads
		 ORDER BY updated_ms DESC, id DESC
		 LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []ThreadInfo
	for rows.Next() {
		var row threadRow
		if err := rows.Scan(
			&row.ID,
			&row.Title,
			&row.CWD,
			&row.UpdatedMs,
			&row.Archived,
			&row.Source,
			&row.ModelProvider,
			&row.Model,
			&row.ReasoningEffort,
		); err != nil {
			return nil, err
		}
		info := s.threadInfoFromRow(row)
		if err := s.hydrateActivity(ctx, &info); err != nil {
			return nil, err
		}
		out = append(out, info)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Service) GetThread(ctx context.Context, threadID string) (*ThreadInfo, error) {
	threadID = strings.TrimSpace(threadID)
	if threadID == "" {
		return nil, ErrThreadNotFound
	}

	row := s.stateDB.QueryRowContext(ctx, `
		SELECT id, title, cwd,
		       COALESCE(NULLIF(updated_at_ms, 0), updated_at * 1000) AS updated_ms,
		       archived, source, model_provider, COALESCE(model, ''), COALESCE(reasoning_effort, '')
		  FROM threads
		 WHERE id = ?`, threadID)

	var scan threadRow
	if err := row.Scan(
		&scan.ID,
		&scan.Title,
		&scan.CWD,
		&scan.UpdatedMs,
		&scan.Archived,
		&scan.Source,
		&scan.ModelProvider,
		&scan.Model,
		&scan.ReasoningEffort,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrThreadNotFound
		}
		return nil, err
	}

	info := s.threadInfoFromRow(scan)
	if err := s.hydrateActivity(ctx, &info); err != nil {
		return nil, err
	}
	return &info, nil
}

func (s *Service) ResumeThread(ctx context.Context, threadID, prompt string) (*ResumeResult, error) {
	threadID = strings.TrimSpace(threadID)
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		return nil, ErrEmptyPrompt
	}

	thread, err := s.GetThread(ctx, threadID)
	if err != nil {
		return nil, err
	}
	if s.threadHasLiveProcess(thread) {
		return nil, ErrAlreadyRunning
	}

	runCtx, cancel := context.WithCancel(ctx)
	cmd := exec.CommandContext(
		runCtx,
		s.binary,
		"exec",
		"--json",
		"--skip-git-repo-check",
		"-C", fallbackCWD(thread.CWD),
		"resume",
		threadID,
		prompt,
	)

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		return nil, fmt.Errorf("codex stdout pipe: %w", err)
	}
	var stderr strings.Builder
	cmd.Stderr = &stderr

	if !s.beginRun(threadID, &activeRun{cmd: cmd, cancel: cancel, startedAt: time.Now()}) {
		cancel()
		return nil, ErrAlreadyRunning
	}
	defer s.endRun(threadID)

	if err := cmd.Start(); err != nil {
		cancel()
		return nil, fmt.Errorf("start codex resume: %w", err)
	}

	result := &ResumeResult{ThreadID: threadID}
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 0, 64*1024), 2*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || !strings.HasPrefix(line, "{") {
			continue
		}
		var event codexEvent
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			continue
		}
		switch event.Type {
		case "thread.started":
			if event.ThreadID != "" {
				result.ThreadID = event.ThreadID
			}
		case "item.completed":
			if event.Item != nil && event.Item.Type == "agent_message" {
				if result.Output == "" {
					result.Output = event.Item.Text
				} else {
					result.Output += "\n\n" + event.Item.Text
				}
			}
		case "turn.completed":
			if event.Usage != nil {
				result.InputTokens = event.Usage.InputTokens
				result.CachedInputTokens = event.Usage.CachedInputTokens
				result.OutputTokens = event.Usage.OutputTokens
			}
		}
	}
	if err := scanner.Err(); err != nil {
		cancel()
		return nil, fmt.Errorf("read codex output: %w", err)
	}

	waitErr := cmd.Wait()
	ctxErr := runCtx.Err()
	cancel()
	if waitErr != nil {
		if ctxErr != nil {
			return nil, ctxErr
		}
		errText := strings.TrimSpace(stderr.String())
		if errText == "" {
			errText = waitErr.Error()
		}
		return nil, fmt.Errorf("codex resume failed: %s", errText)
	}
	return result, nil
}

func (s *Service) CancelThread(threadID string) bool {
	s.mu.Lock()
	run := s.active[threadID]
	s.mu.Unlock()
	if run == nil {
		thread, err := s.GetThread(context.Background(), threadID)
		if err != nil {
			return false
		}
		pid := s.externalThreadPID(thread)
		if pid == 0 {
			return false
		}
		return signalCodexProcess(pid)
	}

	run.cancel()
	if run.cmd != nil && run.cmd.Process != nil {
		_ = run.cmd.Process.Signal(os.Interrupt)
		go func(proc *os.Process) {
			time.Sleep(1500 * time.Millisecond)
			_ = proc.Signal(syscall.SIGKILL)
		}(run.cmd.Process)
	}
	return true
}

func (s *Service) CancelAll() int {
	s.mu.Lock()
	threadIDs := make([]string, 0, len(s.active))
	activePIDs := make(map[int]struct{}, len(s.active))
	for threadID := range s.active {
		threadIDs = append(threadIDs, threadID)
		if run := s.active[threadID]; run != nil && run.cmd != nil && run.cmd.Process != nil {
			activePIDs[run.cmd.Process.Pid] = struct{}{}
		}
	}
	s.mu.Unlock()

	canceled := 0
	for _, threadID := range threadIDs {
		if s.CancelThread(threadID) {
			canceled++
		}
	}

	threads, err := s.ListThreads(context.Background(), 200)
	if err != nil {
		return canceled
	}
	seenPIDs := make(map[int]struct{})
	for pid := range activePIDs {
		seenPIDs[pid] = struct{}{}
	}
	for _, thread := range threads {
		pid := s.externalThreadPID(&thread)
		if pid == 0 {
			continue
		}
		if _, ok := seenPIDs[pid]; ok {
			continue
		}
		seenPIDs[pid] = struct{}{}
		if signalCodexProcess(pid) {
			canceled++
		}
	}
	return canceled
}

func (s *Service) threadInfoFromRow(row threadRow) ThreadInfo {
	return ThreadInfo{
		ID:              row.ID,
		Title:           row.Title,
		CWD:             row.CWD,
		UpdatedAt:       time.UnixMilli(row.UpdatedMs),
		Archived:        row.Archived,
		Source:          row.Source,
		ModelProvider:   row.ModelProvider,
		Model:           row.Model,
		ReasoningEffort: row.ReasoningEffort,
		State:           ThreadStateIdle,
	}
}

func (s *Service) hydrateActivity(ctx context.Context, info *ThreadInfo) error {
	s.mu.Lock()
	run := s.active[info.ID]
	s.mu.Unlock()
	if run != nil {
		info.State = ThreadStateRunning
		info.BridgeManaged = true
		info.LastLogAt = run.startedAt
		return nil
	}

	var processUUID sql.NullString
	var ts sql.NullInt64
	err := s.logsDB.QueryRowContext(ctx, `
		SELECT process_uuid, ts
		  FROM logs
		 WHERE thread_id = ?
		 ORDER BY ts DESC, ts_nanos DESC, id DESC
		 LIMIT 1`, info.ID).
		Scan(&processUUID, &ts)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if processUUID.Valid {
		info.LastProcessUUID = processUUID.String
	}
	if ts.Valid {
		info.LastLogAt = time.Unix(ts.Int64, 0)
		if time.Since(info.LastLogAt) <= recentLogWindow {
			info.State = ThreadStateRunning
		}
	}
	return nil
}

func (s *Service) beginRun(threadID string, run *activeRun) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.active[threadID]; exists {
		return false
	}
	s.active[threadID] = run
	return true
}

func (s *Service) endRun(threadID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.active, threadID)
}

func (s *Service) threadHasLiveProcess(thread *ThreadInfo) bool {
	if thread == nil {
		return false
	}

	s.mu.Lock()
	_, active := s.active[thread.ID]
	s.mu.Unlock()
	if active {
		return true
	}

	return s.externalThreadPID(thread) > 0
}

func (s *Service) externalThreadPID(thread *ThreadInfo) int {
	if thread == nil {
		return 0
	}
	pid := ParsePID(thread.LastProcessUUID)
	if pid <= 0 {
		return 0
	}
	if !processLooksLikeCodex(pid) {
		return 0
	}
	return pid
}

func fallbackCWD(cwd string) string {
	cwd = strings.TrimSpace(cwd)
	if cwd != "" {
		return cwd
	}
	if home, err := os.UserHomeDir(); err == nil {
		return home
	}
	return "/tmp"
}

func openSQLiteReadOnly(path string) (*sql.DB, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	uri := (&url.URL{
		Scheme:   "file",
		Path:     filepath.Clean(path),
		RawQuery: "mode=ro",
	}).String()
	db, err := sql.Open("sqlite", uri)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	if _, err := db.Exec("PRAGMA busy_timeout = 5000"); err != nil {
		_ = db.Close()
		return nil, err
	}
	if _, err := db.Exec("PRAGMA query_only = ON"); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}

func ParsePID(processUUID string) int {
	processUUID = strings.TrimSpace(processUUID)
	if !strings.HasPrefix(processUUID, "pid:") {
		return 0
	}
	parts := strings.SplitN(processUUID, ":", 3)
	if len(parts) < 2 {
		return 0
	}
	pid, _ := strconv.Atoi(parts[1])
	return pid
}

func signalCodexProcess(pid int) bool {
	if pid <= 0 || !processLooksLikeCodex(pid) {
		return false
	}
	proc, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	if err := proc.Signal(os.Interrupt); err != nil {
		return false
	}
	go func(proc *os.Process) {
		time.Sleep(1500 * time.Millisecond)
		if processLooksLikeCodex(proc.Pid) {
			_ = proc.Signal(syscall.SIGKILL)
		}
	}(proc)
	return true
}

func processLooksLikeCodex(pid int) bool {
	if pid <= 0 {
		return false
	}
	cmdline, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "cmdline"))
	if err != nil {
		return false
	}
	return strings.Contains(strings.ToLower(string(cmdline)), "codex")
}
