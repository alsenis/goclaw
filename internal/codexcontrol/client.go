package codexcontrol

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"
)

type Client struct {
	baseURL string
	token   string
	http    *http.Client
}

func NewClient(baseURL, token string, httpClient *http.Client) (*Client, error) {
	baseURL = strings.TrimSpace(baseURL)
	if baseURL == "" {
		return nil, fmt.Errorf("codex bridge URL is required")
	}
	if _, err := url.Parse(baseURL); err != nil {
		return nil, fmt.Errorf("parse codex bridge URL: %w", err)
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Minute}
	}
	return &Client{
		baseURL: strings.TrimRight(baseURL, "/"),
		token:   strings.TrimSpace(token),
		http:    httpClient,
	}, nil
}

func (c *Client) Enabled() bool {
	return c != nil && c.baseURL != ""
}

func (c *Client) ListThreads(ctx context.Context, limit int) ([]ThreadInfo, error) {
	var resp struct {
		Threads []ThreadInfo `json:"threads"`
	}
	if err := c.doJSON(ctx, http.MethodGet, fmt.Sprintf("/v1/threads?limit=%d", limit), nil, &resp); err != nil {
		return nil, err
	}
	return resp.Threads, nil
}

func (c *Client) GetThread(ctx context.Context, threadID string) (*ThreadInfo, error) {
	var thread ThreadInfo
	if err := c.doJSON(ctx, http.MethodGet, "/v1/threads/"+url.PathEscape(strings.TrimSpace(threadID)), nil, &thread); err != nil {
		return nil, err
	}
	return &thread, nil
}

func (c *Client) ResumeThread(ctx context.Context, threadID, prompt string) (*ResumeResult, error) {
	var result ResumeResult
	if err := c.doJSON(ctx, http.MethodPost, path.Join("/v1/threads", url.PathEscape(strings.TrimSpace(threadID)), "resume"), ResumeRequest{Prompt: prompt}, &result); err != nil {
		return nil, err
	}
	return &result, nil
}

func (c *Client) CancelThread(ctx context.Context, threadID string) (*CancelResult, error) {
	var result CancelResult
	if err := c.doJSON(ctx, http.MethodPost, path.Join("/v1/threads", url.PathEscape(strings.TrimSpace(threadID)), "cancel"), map[string]any{}, &result); err != nil {
		return nil, err
	}
	return &result, nil
}

func (c *Client) CancelAll(ctx context.Context) (*CancelResult, error) {
	var result CancelResult
	if err := c.doJSON(ctx, http.MethodPost, "/v1/runs/cancel", map[string]any{}, &result); err != nil {
		return nil, err
	}
	return &result, nil
}

func (c *Client) Health(ctx context.Context) error {
	return c.doJSON(ctx, http.MethodGet, "/health", nil, &map[string]any{})
}

func (c *Client) doJSON(ctx context.Context, method, route string, body any, out any) error {
	if c == nil {
		return fmt.Errorf("codex bridge is not configured")
	}
	var payload *bytes.Reader
	if body == nil {
		payload = bytes.NewReader(nil)
	} else {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		payload = bytes.NewReader(raw)
	}

	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+route, payload)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		var apiErr struct {
			Error string `json:"error"`
		}
		if json.NewDecoder(resp.Body).Decode(&apiErr) == nil && strings.TrimSpace(apiErr.Error) != "" {
			return fmt.Errorf("%s", apiErr.Error)
		}
		return fmt.Errorf("codex bridge request failed: %s", resp.Status)
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}
