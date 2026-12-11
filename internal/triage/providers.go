package triage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"strings"
	"time"

	"github.com/moroz/reverse-ats/internal/config"
)

// Complete sends a system + user prompt to the configured LLM provider.
func Complete(ctx context.Context, cfg config.LLMConfig, system, user string) (string, error) {
	timeout := 180 * time.Second
	if cfg.TimeoutMs > 0 {
		timeout = time.Duration(cfg.TimeoutMs) * time.Millisecond
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	secrets := config.LoadSecrets()
	client := &http.Client{Timeout: timeout}

	switch cfg.Provider {
	case "anthropic":
		keyEnv := cfg.APIKeyEnv
		if keyEnv == "" {
			keyEnv = "ANTHROPIC_API_KEY"
		}
		key := config.Secret(keyEnv, secrets)
		if key == "" {
			return "", fmt.Errorf("no API key: set %s in env or ~/.config/jobhunt/secrets.env", keyEnv)
		}
		baseURL := strings.TrimRight(cfg.BaseURL, "/")
		if baseURL == "" {
			baseURL = "https://api.anthropic.com"
		}
		modelName := cfg.Model
		if modelName == "" {
			modelName = "claude-sonnet-4-5"
		}
		payload := map[string]any{
			"model":      modelName,
			"max_tokens": 1200,
			"system":     system,
			"messages":   []map[string]string{{"role": "user", "content": user}},
		}
		body, _ := json.Marshal(payload)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/v1/messages", bytes.NewReader(body))
		if err != nil {
			return "", err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("x-api-key", key)
		req.Header.Set("anthropic-version", "2023-06-01")
		resp, err := client.Do(req)
		if err != nil {
			return "", err
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return "", fmt.Errorf("anthropic %d: %s", resp.StatusCode, trimErr(raw))
		}
		var parsed struct {
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		}
		if err := json.Unmarshal(raw, &parsed); err != nil {
			return "", err
		}
		var out strings.Builder
		for _, blk := range parsed.Content {
			if blk.Type == "text" {
				out.WriteString(blk.Text)
			}
		}
		return out.String(), nil

	case "openai":
		keyEnv := cfg.APIKeyEnv
		if keyEnv == "" {
			keyEnv = "OPENAI_API_KEY"
		}
		key := config.Secret(keyEnv, secrets)
		baseURL := strings.TrimRight(cfg.BaseURL, "/")
		if baseURL == "" {
			baseURL = "https://api.openai.com/v1"
		}
		isLocal := strings.Contains(baseURL, "localhost") || strings.Contains(baseURL, "127.0.0.1")
		if key == "" && !isLocal {
			return "", fmt.Errorf("no API key: set %s in env or ~/.config/jobhunt/secrets.env", keyEnv)
		}
		modelName := cfg.Model
		if modelName == "" {
			modelName = "gpt-4o-mini"
		}
		payload := map[string]any{
			"model": modelName,
			"messages": []map[string]string{
				{"role": "system", "content": system},
				{"role": "user", "content": user},
			},
			"response_format": map[string]string{"type": "json_object"},
		}
		body, _ := json.Marshal(payload)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/chat/completions", bytes.NewReader(body))
		if err != nil {
			return "", err
		}
		req.Header.Set("Content-Type", "application/json")
		if key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
		resp, err := client.Do(req)
		if err != nil {
			return "", err
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return "", fmt.Errorf("openai-compatible %d: %s", resp.StatusCode, trimErr(raw))
		}
		var parsed struct {
			Choices []struct {
				Message struct {
					Content string `json:"content"`
				} `json:"message"`
			} `json:"choices"`
		}
		if err := json.Unmarshal(raw, &parsed); err != nil {
			return "", err
		}
		if len(parsed.Choices) == 0 {
			return "", nil
		}
		return parsed.Choices[0].Message.Content, nil

	case "command":
		if len(cfg.Command) == 0 {
			return "", errors.New(`provider "command" needs "command": ["prog", "arg", ...]`)
		}
		cmd := exec.CommandContext(ctx, cfg.Command[0], cfg.Command[1:]...)
		cmd.Stdin = strings.NewReader(system + "\n\n---\n\n" + user)
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			return "", fmt.Errorf("%s failed: %v (%s)", cfg.Command[0], err, trimErr(stderr.Bytes()))
		}
		return stdout.String(), nil

	case "agent":
		return "", errors.New(`provider "agent" has no API: use "jobhunt triage export" and let your agent fill in the results file`)

	default:
		return "", fmt.Errorf("unknown LLM provider %q", cfg.Provider)
	}
}

func trimErr(b []byte) string {
	s := strings.TrimSpace(string(b))
	if len(s) > 300 {
		return s[:300]
	}
	return s
}
