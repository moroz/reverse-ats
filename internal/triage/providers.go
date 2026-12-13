package triage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/moroz/reverse-ats/internal/config"
	"github.com/moroz/reverse-ats/internal/secrets"
)

// ResolveHarness picks a concrete harness binary ("claude", "agy", or "codex")
// from provider/harness config. When harness is empty or "auto", it selects the
// first available CLI on PATH in order: claude, agy, codex.
func ResolveHarness(provider, harness string) (string, error) {
	p := strings.ToLower(strings.TrimSpace(provider))
	h := strings.ToLower(strings.TrimSpace(harness))
	target := p
	if p == "harness" {
		target = h
	}
	if target == "" || target == "auto" {
		for _, candidate := range []string{"codex", "claude", "agy"} {
			if _, err := exec.LookPath(candidate); err == nil {
				return candidate, nil
			}
		}
		return "", errors.New("no coding harness found on PATH (install codex, claude, or agy, or configure an API provider in config/llm.toml)")
	}
	switch target {
	case "claude", "agy", "codex":
		return target, nil
	default:
		return "", fmt.Errorf("unknown harness %q (expected auto, claude, agy, or codex)", target)
	}
}

// BuildHarnessExec constructs the non-interactive headless argv and stdin payload
// for forking to a local coding agent harness (claude, agy, or codex).
func BuildHarnessExec(provider, harness, modelName, prompt string) (bin string, args []string, stdin string, err error) {
	h, err := ResolveHarness(provider, harness)
	if err != nil {
		return "", nil, "", err
	}
	modelName = strings.TrimSpace(modelName)
	switch h {
	case "claude":
		args = []string{"-p", "--output-format", "text", "--tools", "", "--no-session-persistence"}
		if modelName != "" {
			args = append(args, "--model", modelName)
		}
		return "claude", args, prompt, nil
	case "agy":
		args = []string{"--output-format", "text", "--disable-slash-commands", "--sandbox"}
		if modelName != "" {
			args = append(args, "--model", modelName)
		}
		args = append(args, "--print", prompt)
		return "agy", args, "", nil
	case "codex":
		args = []string{"exec", "--ephemeral", "--skip-git-repo-check", "--sandbox", "read-only", "-c", "model_reasoning_effort=low"}
		if modelName != "" {
			args = append(args, "--model", modelName)
		}
		args = append(args, "-")
		return "codex", args, prompt, nil
	default:
		return "", nil, "", fmt.Errorf("unsupported harness %q", h)
	}
}

// sanitizedChildEnv strips jobhunt mail/DB/encryption secrets and nested-session
// guards (CLAUDECODE) before forking a local harness subprocess.
func sanitizedChildEnv(environ []string) []string {
	out := make([]string, 0, len(environ))
	for _, kv := range environ {
		k, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		ku := strings.ToUpper(k)
		if ku == "CLAUDECODE" ||
			ku == "JOBHUNT_SECRET_KEY_BASE" ||
			ku == "SECRET_KEY_BASE" ||
			strings.HasPrefix(ku, "FASTMAIL_") ||
			strings.HasPrefix(ku, "IMAP_") ||
			strings.HasPrefix(ku, "JMAP_") ||
			strings.HasPrefix(ku, "TURSO_") {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// CompleteOptions tunes a single LLM completion call.
type CompleteOptions struct {
	MaxTokens int
}

// Complete sends a system + user prompt to the configured LLM provider.
func Complete(ctx context.Context, cfg config.LLMConfig, system, user string) (string, error) {
	return CompleteWithOptions(ctx, cfg, system, user, CompleteOptions{})
}

// CompleteWithOptions sends a system + user prompt to the configured LLM provider with optional overrides.
func CompleteWithOptions(ctx context.Context, cfg config.LLMConfig, system, user string, opts CompleteOptions) (string, error) {
	timeout := 180 * time.Second
	if cfg.TimeoutMs > 0 {
		timeout = time.Duration(cfg.TimeoutMs) * time.Millisecond
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	client := &http.Client{Timeout: timeout}
	maxTokens := opts.MaxTokens
	if maxTokens <= 0 {
		maxTokens = 1200
	}

	switch cfg.Provider {
	case "anthropic":
		keyEnv := cfg.APIKeyEnv
		if keyEnv == "" {
			keyEnv = "ANTHROPIC_API_KEY"
		}
		key := secrets.Get(keyEnv)
		if key == "" {
			return "", fmt.Errorf("no API key: run 'jobhunt secrets set %s' (OS keyring) or set %s in your environment", keyEnv, keyEnv)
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
			"max_tokens": maxTokens,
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
		key := secrets.Get(keyEnv)
		baseURL := strings.TrimRight(cfg.BaseURL, "/")
		if baseURL == "" {
			baseURL = "https://api.openai.com/v1"
		}
		isLocal := strings.Contains(baseURL, "localhost") || strings.Contains(baseURL, "127.0.0.1")
		if key == "" && !isLocal {
			return "", fmt.Errorf("no API key: run 'jobhunt secrets set %s' (OS keyring) or set %s in your environment", keyEnv, keyEnv)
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

	case "harness", "claude", "agy", "codex":
		prompt := system + "\n\n---\n\n" + user
		bin, args, stdin, err := BuildHarnessExec(cfg.Provider, cfg.Harness, cfg.Model, prompt)
		if err != nil {
			return "", err
		}
		cmd := exec.CommandContext(ctx, bin, args...)
		cmd.Env = sanitizedChildEnv(os.Environ())
		if stdin != "" {
			cmd.Stdin = strings.NewReader(stdin)
		}
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			return "", fmt.Errorf("%s failed: %v (%s)", bin, err, trimErr(stderr.Bytes()))
		}
		return stdout.String(), nil

	case "command":
		if len(cfg.Command) == 0 {
			return "", errors.New(`provider "command" needs "command": ["prog", "arg", ...]`)
		}
		cmd := exec.CommandContext(ctx, cfg.Command[0], cfg.Command[1:]...)
		cmd.Env = sanitizedChildEnv(os.Environ())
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
