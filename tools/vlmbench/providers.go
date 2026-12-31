package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

const (
	ProviderHeuristic = "heuristic"
	ProviderOpenAI    = "openai"
	ProviderGemini    = "gemini"

	DefaultOpenAIBaseURL = "https://api.openai.com/v1"
	DefaultOpenAIModel   = "gpt-4o"

	DefaultGeminiBaseURL = "https://generativelanguage.googleapis.com"
	DefaultGeminiModel   = "gemini-2.5-flash"

	maxAPIResponseBytes = 4 << 20 // 4 MiB cap on HTTP response bodies
)

// SolverResponse carries the raw text completion and token usage from a provider.
type SolverResponse struct {
	RawText      string
	InputTokens  int64
	OutputTokens int64
}

// Solver predicts puzzle answers from public Sample attributes only.
type Solver interface {
	Name() string
	Model() string
	Solve(ctx context.Context, s Sample) (SolverResponse, error)
}

// OpenAISolver queries an OpenAI-compatible Vision Chat Completions endpoint
// (OpenAI, local vLLM / Ollama Qwen-VL / Llama-Vision, or Gemini OpenAI-compat).
type OpenAISolver struct {
	BaseURL   string
	ModelName string
	APIKey    string
	Client    *http.Client
}

func (o *OpenAISolver) Name() string { return ProviderOpenAI }
func (o *OpenAISolver) Model() string {
	if o.ModelName != "" {
		return o.ModelName
	}
	return DefaultOpenAIModel
}

type openAIChatRequest struct {
	Model       string          `json:"model"`
	Temperature float64         `json:"temperature"`
	Messages    []openAIMessage `json:"messages"`
}

type openAIMessage struct {
	Role    string `json:"role"`
	Content any    `json:"content"`
}

type openAIContentPart struct {
	Type     string          `json:"type"`
	Text     string          `json:"text,omitempty"`
	ImageURL *openAIImageURL `json:"image_url,omitempty"`
}

type openAIImageURL struct {
	URL string `json:"url"`
}

type openAIChatResponse struct {
	Choices []struct {
		Message struct {
			Content json.RawMessage `json:"content"`
		} `json:"message"`
	} `json:"choices"`
	Usage struct {
		PromptTokens     int64 `json:"prompt_tokens"`
		CompletionTokens int64 `json:"completion_tokens"`
	} `json:"usage"`
}

func (o *OpenAISolver) Solve(ctx context.Context, s Sample) (SolverResponse, error) {
	baseURL := strings.TrimRight(strings.TrimSpace(o.BaseURL), "/")
	if baseURL == "" {
		baseURL = DefaultOpenAIBaseURL
	}
	endpoint := baseURL + "/chat/completions"

	parts := []openAIContentPart{
		{Type: "text", Text: BuildUserPrompt(s)},
		{Type: "image_url", ImageURL: &openAIImageURL{URL: s.ImageDataURL}},
	}
	if s.PromptImageDataURL != "" {
		parts = append(parts, openAIContentPart{
			Type:     "image_url",
			ImageURL: &openAIImageURL{URL: s.PromptImageDataURL},
		})
	}

	reqPayload := openAIChatRequest{
		Model:       o.Model(),
		Temperature: 0,
		Messages: []openAIMessage{
			{Role: "system", Content: SystemPrompt()},
			{Role: "user", Content: parts},
		},
	}
	bodyBytes, err := json.Marshal(reqPayload)
	if err != nil {
		return SolverResponse{}, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return SolverResponse{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	if strings.TrimSpace(o.APIKey) != "" {
		req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(o.APIKey))
	}

	client := o.Client
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return SolverResponse{}, err
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, maxAPIResponseBytes))
	if err != nil {
		return SolverResponse{}, fmt.Errorf("read openai response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return SolverResponse{}, fmt.Errorf("openai HTTP %d: %s", resp.StatusCode, truncateErrBody(respBytes))
	}

	var parsed openAIChatResponse
	if err := json.Unmarshal(respBytes, &parsed); err != nil {
		return SolverResponse{}, fmt.Errorf("decode openai response json: %w", err)
	}
	if len(parsed.Choices) == 0 {
		return SolverResponse{}, errors.New("openai response contained zero choices")
	}
	contentText, err := decodeOpenAIMessageContent(parsed.Choices[0].Message.Content)
	if err != nil {
		return SolverResponse{}, err
	}
	return SolverResponse{
		RawText:      contentText,
		InputTokens:  parsed.Usage.PromptTokens,
		OutputTokens: parsed.Usage.CompletionTokens,
	}, nil
}

func decodeOpenAIMessageContent(raw json.RawMessage) (string, error) {
	var str string
	if err := json.Unmarshal(raw, &str); err == nil {
		return str, nil
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &parts); err == nil {
		var b strings.Builder
		for _, p := range parts {
			b.WriteString(p.Text)
		}
		return b.String(), nil
	}
	return "", errors.New("unsupported openai message.content format")
}

// GeminiSolver queries Google Gemini's native REST generateContent endpoint.
type GeminiSolver struct {
	BaseURL   string
	ModelName string
	APIKey    string
	Client    *http.Client
}

func (g *GeminiSolver) Name() string { return ProviderGemini }
func (g *GeminiSolver) Model() string {
	if g.ModelName != "" {
		return g.ModelName
	}
	return DefaultGeminiModel
}

type geminiGenerateRequest struct {
	SystemInstruction *geminiContent         `json:"systemInstruction,omitempty"`
	Contents          []geminiContent        `json:"contents"`
	GenerationConfig  geminiGenerationConfig `json:"generationConfig"`
}

type geminiContent struct {
	Role  string       `json:"role,omitempty"`
	Parts []geminiPart `json:"parts"`
}

type geminiPart struct {
	Text       string            `json:"text,omitempty"`
	InlineData *geminiInlineData `json:"inlineData,omitempty"`
}

type geminiInlineData struct {
	MimeType string `json:"mimeType"`
	Data     string `json:"data"`
}

type geminiGenerationConfig struct {
	Temperature      float64 `json:"temperature"`
	ResponseMimeType string  `json:"responseMimeType"`
}

type geminiGenerateResponse struct {
	Candidates []struct {
		Content struct {
			Parts []struct {
				Text string `json:"text"`
			} `json:"parts"`
		} `json:"content"`
	} `json:"candidates"`
	UsageMetadata struct {
		PromptTokenCount     int64 `json:"promptTokenCount"`
		CandidatesTokenCount int64 `json:"candidatesTokenCount"`
	} `json:"usageMetadata"`
}

func (g *GeminiSolver) Solve(ctx context.Context, s Sample) (SolverResponse, error) {
	baseURL := strings.TrimRight(strings.TrimSpace(g.BaseURL), "/")
	if baseURL == "" {
		baseURL = DefaultGeminiBaseURL
	}
	endpoint := fmt.Sprintf("%s/v1beta/models/%s:generateContent", baseURL, url.PathEscape(g.Model()))

	mainMime, mainRaw, err := ParseDataURL(s.ImageDataURL)
	if err != nil {
		return SolverResponse{}, fmt.Errorf("parse sample image: %w", err)
	}
	parts := []geminiPart{
		{Text: BuildUserPrompt(s)},
		{InlineData: &geminiInlineData{
			MimeType: mainMime,
			Data:     base64.StdEncoding.EncodeToString(mainRaw),
		}},
	}
	if s.PromptImageDataURL != "" {
		pMime, pRaw, err := ParseDataURL(s.PromptImageDataURL)
		if err != nil {
			return SolverResponse{}, fmt.Errorf("parse prompt image: %w", err)
		}
		parts = append(parts, geminiPart{
			InlineData: &geminiInlineData{
				MimeType: pMime,
				Data:     base64.StdEncoding.EncodeToString(pRaw),
			},
		})
	}

	reqPayload := geminiGenerateRequest{
		SystemInstruction: &geminiContent{
			Parts: []geminiPart{{Text: SystemPrompt()}},
		},
		Contents: []geminiContent{
			{Role: "user", Parts: parts},
		},
		GenerationConfig: geminiGenerationConfig{
			Temperature:      0,
			ResponseMimeType: "application/json",
		},
	}
	bodyBytes, err := json.Marshal(reqPayload)
	if err != nil {
		return SolverResponse{}, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return SolverResponse{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	if strings.TrimSpace(g.APIKey) != "" {
		req.Header.Set("x-goog-api-key", strings.TrimSpace(g.APIKey))
	}

	client := g.Client
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return SolverResponse{}, err
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, maxAPIResponseBytes))
	if err != nil {
		return SolverResponse{}, fmt.Errorf("read gemini response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return SolverResponse{}, fmt.Errorf("gemini HTTP %d: %s", resp.StatusCode, truncateErrBody(respBytes))
	}

	var parsed geminiGenerateResponse
	if err := json.Unmarshal(respBytes, &parsed); err != nil {
		return SolverResponse{}, fmt.Errorf("decode gemini response json: %w", err)
	}
	if len(parsed.Candidates) == 0 {
		return SolverResponse{}, errors.New("gemini response contained zero candidates")
	}
	var textBuilder strings.Builder
	for _, p := range parsed.Candidates[0].Content.Parts {
		textBuilder.WriteString(p.Text)
	}
	return SolverResponse{
		RawText:      textBuilder.String(),
		InputTokens:  parsed.UsageMetadata.PromptTokenCount,
		OutputTokens: parsed.UsageMetadata.CandidatesTokenCount,
	}, nil
}

func truncateErrBody(b []byte) string {
	s := strings.TrimSpace(string(b))
	if len(s) > 240 {
		return s[:240] + "..."
	}
	return s
}
