package tradeideas

// ---------------------------------------------------------------------------
// Trade ideas through Google's Gemini API (generateContent at
// generativelanguage.googleapis.com). MODEL_API_KEY picks the model by
// its prefix: a Google AI Studio key (AQ. or the older AIza, free or
// paid tier, the same endpoint for all) asks Gemini, any other key asks Meta's Muse
// Wonder, and no key falls back to Gemma on Cloudflare Workers AI.
// GEMINI_MODEL picks the Gemini model (gemini-4-hydrogen when unset).
// Same contract as the other calls: the key travels in the
// x-goog-api-key header only, never a URL query, never a log line, and
// the answer is capped before it is stored.
// ---------------------------------------------------------------------------

import (
	"bytes"
	"context"
	"fmt"
	json "github.com/goccy/go-json"
	"io"
	"net/http"
	"strings"

	"evesynapse/internal/app/module"
	"evesynapse/internal/ideas"
)

const (
	// geminiAIModel is the model asked when GEMINI_MODEL is unset.
	geminiAIModel   = ideas.GeminiModel
	geminiAIAPIBase = "https://generativelanguage.googleapis.com/v1beta"
	// geminiThinkingLevel bounds Gemini 4's hidden thinking. Gemini 4
	// takes LOW, MEDIUM, HIGH or XHIGH and answers HTTP 400 to
	// thinkingBudget or MINIMAL, so neither is ever sent.
	geminiThinkingLevel = "HIGH"
	// geminiPageMaxTokens caps Gemini's combined hidden thinking and
	// visible output tokens for a page refresh.
	geminiPageMaxTokens = 32000
)

// geminiRequest is one generateContent call: the analyst framing as
// the system instruction, a single user turn, and output capped by the
// ask that sends it.
type geminiRequest struct {
	SystemInstruction geminiContent          `json:"systemInstruction"`
	Contents          []geminiContent        `json:"contents"`
	GenerationConfig  geminiGenerationConfig `json:"generationConfig"`
}

type geminiContent struct {
	Role  string       `json:"role,omitempty"`
	Parts []geminiPart `json:"parts"`
}

type geminiPart struct {
	Text string `json:"text"`
}

type geminiGenerationConfig struct {
	MaxOutputTokens int                  `json:"maxOutputTokens,omitempty"`
	ThinkingConfig  geminiThinkingConfig `json:"thinkingConfig"`
}

type geminiThinkingConfig struct {
	ThinkingLevel string `json:"thinkingLevel"`
}

// geminiResponse is the generateContent envelope, decoded leniently.
// The answer is the text of the first candidate's parts, skipping
// thought parts. A finish reason other than STOP (cut off at the token
// limit, blocked for safety or recitation) is refused even when it
// carries some text: half an analysis must not replace a whole one.
// UsageMetadata and PromptFeedback are read for error reporting.
type geminiResponse struct {
	Candidates []struct {
		Content struct {
			Parts []struct {
				Text    string `json:"text"`
				Thought bool   `json:"thought"`
			} `json:"parts"`
		} `json:"content"`
		FinishReason string `json:"finishReason"`
	} `json:"candidates"`
	PromptFeedback *struct {
		BlockReason string `json:"blockReason"`
	} `json:"promptFeedback"`
	UsageMetadata *struct {
		CandidatesTokenCount int `json:"candidatesTokenCount"`
		ThoughtsTokenCount   int `json:"thoughtsTokenCount"`
	} `json:"usageMetadata"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// callGeminiAI runs one Gemini call and returns the answer text,
// truncated to bodyCap, with thinking set to geminiThinkingLevel and
// combined thinking plus visible output capped at maxOutputTokens. A
// response the cap cut short finishes with MAX_TOKENS and is refused
// below, never half-stored. apiBase is a parameter for tests;
// production passes geminiAIAPIBase.
func callGeminiAI(ctx context.Context, client *http.Client, apiBase, apiKey, model, prompt string, bodyCap, maxOutputTokens int) (string, error) {
	if apiKey == "" {
		return "", fmt.Errorf("gemini: no API key configured")
	}
	if !validGeminiModel(model) {
		return "", fmt.Errorf("gemini: GEMINI_MODEL is malformed")
	}
	var buf bytes.Buffer
	if err := json.NewEncoder(&buf).Encode(geminiRequest{
		SystemInstruction: geminiContent{Parts: []geminiPart{{Text: "You are a trade analyst for the video game EVE Online."}}},
		Contents:          []geminiContent{{Role: "user", Parts: []geminiPart{{Text: prompt}}}},
		GenerationConfig: geminiGenerationConfig{
			MaxOutputTokens: maxOutputTokens,
			ThinkingConfig:  geminiThinkingConfig{ThinkingLevel: geminiThinkingLevel},
		},
	}); err != nil {
		return "", fmt.Errorf("gemini: encode request: %w", err)
	}
	endpoint := strings.TrimSuffix(apiBase, "/") + "/models/" + model + ":generateContent"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, &buf)
	if err != nil {
		return "", fmt.Errorf("gemini: build request: %w", err)
	}
	req.Header.Set("x-goog-api-key", apiKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("gemini: call: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, tradeIdeasRespCap))
	if err != nil {
		return "", fmt.Errorf("gemini: read response: %w", err)
	}
	var decoded geminiResponse
	decodeErr := json.Unmarshal(raw, &decoded)
	if resp.StatusCode != http.StatusOK {
		if decodeErr == nil && decoded.Error != nil && decoded.Error.Message != "" {
			return "", fmt.Errorf("gemini: status %d: %s", resp.StatusCode, module.Clip(decoded.Error.Message, 200))
		}
		return "", fmt.Errorf("gemini: status %d", resp.StatusCode)
	}
	if decodeErr != nil {
		return "", fmt.Errorf("gemini: decode response: %w", decodeErr)
	}
	if len(decoded.Candidates) == 0 {
		if decoded.PromptFeedback != nil && decoded.PromptFeedback.BlockReason != "" {
			return "", fmt.Errorf("gemini: prompt blocked (%s)", module.Clip(decoded.PromptFeedback.BlockReason, 40))
		}
		return "", fmt.Errorf("gemini: model call returned no candidates")
	}
	cand := decoded.Candidates[0]
	if cand.FinishReason != "STOP" {
		reason := cand.FinishReason
		if reason == "" {
			reason = "missing"
		}
		if u := decoded.UsageMetadata; u != nil && (u.CandidatesTokenCount > 0 || u.ThoughtsTokenCount > 0) {
			return "", fmt.Errorf("gemini: finish reason %s (%d output tokens, %d thinking)",
				module.Clip(reason, 40), u.CandidatesTokenCount, u.ThoughtsTokenCount)
		}
		return "", fmt.Errorf("gemini: finish reason %s", module.Clip(reason, 40))
	}
	var answer strings.Builder
	for _, part := range cand.Content.Parts {
		if !part.Thought {
			answer.WriteString(part.Text)
		}
	}
	text := strings.TrimSpace(answer.String())
	if text == "" {
		return "", fmt.Errorf("gemini: model call returned no answer")
	}
	return module.Clip(text, bodyCap), nil
}

// geminiModelFor is the Gemini model a refresh asks: GEMINI_MODEL when
// set, else geminiAIModel. A malformed value is passed through so the
// call refuses it and the refresh logs and backs off.
func geminiModelFor(cfg module.ModelConfig) string {
	if cfg.GeminiModel == "" {
		return geminiAIModel
	}
	return cfg.GeminiModel
}

// validGeminiModel checks a model ID before it becomes part of the URL
// path: "gemini-" then lowercase letters, digits, dots and dashes, at
// most 64 bytes.
func validGeminiModel(model string) bool {
	rest, ok := strings.CutPrefix(model, "gemini-")
	if !ok || rest == "" || len(model) > 64 {
		return false
	}
	return strings.IndexFunc(rest, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '.')
	}) < 0
}
