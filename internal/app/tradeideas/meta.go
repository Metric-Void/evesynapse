package tradeideas

// ---------------------------------------------------------------------------
// Trade ideas through Meta's Muse Wonder model (the Responses API at
// api.meta.ai), the alternative to Gemma on Cloudflare Workers AI.
// With MODEL_API_KEY set, the refresh asks Muse Wonder; without it,
// Gemma, as before. Same contract as the Cloudflare call: the key
// travels in the Authorization header only, never a URL, never a
// log line, and the answer is capped before it is stored.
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
	metaAIModel   = ideas.MuseModel
	metaAIAPIBase = "https://api.meta.ai/v1"
	// metaAIReasoningEffort bounds Muse Wonder's internal reasoning
	// depth on the Responses API. Omitting reasoning leaves the model
	// at its "max" default, which can spend the token budget before
	// finishing the visible list of ideas.
	metaAIReasoningEffort = "medium"
	// metaAIPageMaxTokens caps Muse Wonder's combined hidden reasoning
	// and visible output tokens for a page refresh.
	metaAIPageMaxTokens = 32000
)

type metaAIReasoning struct {
	Effort string `json:"effort"`
}

// metaAIRequest is one Responses API call: a single user turn, no
// streaming, bounded reasoning effort, and its output capped by the
// ask that sends it.
type metaAIRequest struct {
	Model           string           `json:"model"`
	Input           []metaAIMessage  `json:"input"`
	Reasoning       *metaAIReasoning `json:"reasoning,omitempty"`
	Stream          bool             `json:"stream"`
	MaxOutputTokens int              `json:"max_output_tokens,omitempty"`
}

type metaAIMessage struct {
	Role    string          `json:"role"`
	Content []metaAIContent `json:"content"`
}

type metaAIContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// metaAIResponse is the Responses API envelope, decoded leniently:
// the answer is every output_text part of every output message, and
// a top-level output_text (the convenience field some responses
// carry) is read when no parts are. A status other than "completed"
// (an answer cut off at its token limit, a failed run) is refused
// even when it carries some text: half an analysis must not replace
// a whole one. IncompleteDetails and Usage are read for error
// reporting when a call stops early.
type metaAIResponse struct {
	Status            string `json:"status"`
	IncompleteDetails *struct {
		Reason string `json:"reason"`
	} `json:"incomplete_details"`
	Usage *struct {
		OutputTokens        int `json:"output_tokens"`
		OutputTokensDetails *struct {
			ReasoningTokens int `json:"reasoning_tokens"`
		} `json:"output_tokens_details"`
	} `json:"usage"`
	Output []struct {
		Type    string `json:"type"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	} `json:"output"`
	OutputText string `json:"output_text"`
	Error      *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// callMetaAI runs one Muse Wonder call and returns the answer text,
// truncated to bodyCap, with reasoning effort set to
// metaAIReasoningEffort and combined reasoning plus visible output
// capped at maxOutputTokens. A response the cap cut short reports a
// status other than "completed" and is refused below, never
// half-stored. The analyst framing the Cloudflare call sends as a
// system message leads the user turn here. apiBase is a parameter for
// tests; production passes metaAIAPIBase.
func callMetaAI(ctx context.Context, client *http.Client, apiBase, apiKey, model, prompt string, bodyCap, maxOutputTokens int) (string, error) {
	if apiKey == "" {
		return "", fmt.Errorf("meta ai: no API key configured")
	}
	var buf bytes.Buffer
	if err := json.NewEncoder(&buf).Encode(metaAIRequest{
		Model:           model,
		Reasoning:       &metaAIReasoning{Effort: metaAIReasoningEffort},
		MaxOutputTokens: maxOutputTokens,
		Input: []metaAIMessage{{
			Role: "user",
			Content: []metaAIContent{{
				Type: "input_text",
				Text: "You are a trade analyst for the video game EVE Online.\n\n" + prompt,
			}},
		}},
	}); err != nil {
		return "", fmt.Errorf("meta ai: encode request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(apiBase, "/")+"/responses", &buf)
	if err != nil {
		return "", fmt.Errorf("meta ai: build request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("meta ai: call: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, tradeIdeasRespCap))
	if err != nil {
		return "", fmt.Errorf("meta ai: read response: %w", err)
	}
	var decoded metaAIResponse
	decodeErr := json.Unmarshal(raw, &decoded)
	if resp.StatusCode != http.StatusOK {
		if decodeErr == nil && decoded.Error != nil && decoded.Error.Message != "" {
			return "", fmt.Errorf("meta ai: status %d: %s", resp.StatusCode, module.Clip(decoded.Error.Message, 200))
		}
		return "", fmt.Errorf("meta ai: status %d", resp.StatusCode)
	}
	if decodeErr != nil {
		return "", fmt.Errorf("meta ai: decode response: %w", decodeErr)
	}
	if decoded.Status != "" && decoded.Status != "completed" {
		var details []string
		if decoded.IncompleteDetails != nil && decoded.IncompleteDetails.Reason != "" {
			details = append(details, "reason "+module.Clip(decoded.IncompleteDetails.Reason, 40))
		}
		if decoded.Error != nil && decoded.Error.Message != "" {
			details = append(details, module.Clip(decoded.Error.Message, 200))
		}
		if decoded.Usage != nil && decoded.Usage.OutputTokens > 0 {
			if decoded.Usage.OutputTokensDetails != nil && decoded.Usage.OutputTokensDetails.ReasoningTokens > 0 {
				details = append(details, fmt.Sprintf("%d output tokens, %d reasoning",
					decoded.Usage.OutputTokens, decoded.Usage.OutputTokensDetails.ReasoningTokens))
			} else {
				details = append(details, fmt.Sprintf("%d output tokens", decoded.Usage.OutputTokens))
			}
		}
		if len(details) > 0 {
			return "", fmt.Errorf("meta ai: response %s (%s)", module.Clip(decoded.Status, 40), strings.Join(details, "; "))
		}
		return "", fmt.Errorf("meta ai: response %s", module.Clip(decoded.Status, 40))
	}
	var answer strings.Builder
	for _, out := range decoded.Output {
		for _, part := range out.Content {
			if part.Type == "output_text" {
				answer.WriteString(part.Text)
			}
		}
	}
	text := strings.TrimSpace(answer.String())
	if text == "" {
		text = strings.TrimSpace(decoded.OutputText)
	}
	if text == "" {
		return "", fmt.Errorf("meta ai: model call returned no answer")
	}
	return module.Clip(text, bodyCap), nil
}
