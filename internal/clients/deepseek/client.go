// Package deepseek implements the offer filter with the DeepSeek chat API.
//
// The model is used only to interpret the observations of a watch item: given
// the offers returned by the price source, it answers which ones match the
// observations (1 kg instead of 700 g, boneless instead of with bone...).
package deepseek

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/glenerpizzolato/back-prices/internal/alerts"
)

const systemPrompt = `Você filtra ofertas de preço de supermercado.

Recebe um item, as observações do usuário e uma lista numerada de ofertas encontradas.
Responda somente com JSON no formato {"keep": [índices]}, mantendo apenas as ofertas que atendem às observações.
Não invente ofertas: os índices precisam existir na lista recebida.
Se nenhuma oferta atender, responda {"keep": []}.
Se as observações não restringirem nada, mantenha todas as ofertas.`

// DefaultModel is the chat model used by the filter. It is a code constant, not
// an environment variable: the model is a property of the integration, not of
// the deployment.
const DefaultModel = "deepseek-chat"

// DefaultTimeout is the timeout of one DeepSeek call. It is a code constant,
// not an environment variable: a timeout is a property of the integration, not
// of the deployment.
const DefaultTimeout = 30 * time.Second

// Client is a DeepSeek chat completions client. Without an API key it is inert
// and the filter keeps every offer, so the service still runs locally.
type Client struct {
	apiKey  string
	baseURL string
	model   string
	http    *http.Client
}

func NewClient(apiKey, baseURL string) *Client {
	return &Client{
		apiKey:  strings.TrimSpace(apiKey),
		baseURL: strings.TrimRight(baseURL, "/"),
		model:   DefaultModel,
		http:    &http.Client{Timeout: DefaultTimeout},
	}
}

// Enabled reports whether the client has an API key to call the model.
func (c *Client) Enabled() bool {
	return c != nil && c.apiKey != ""
}

// Filter keeps only the offers the model accepts for the observations. Without
// a key, without observations or without offers it is a pass-through: there is
// nothing to interpret.
func (c *Client) Filter(ctx context.Context, item, observations string, offers []alerts.Offer) ([]alerts.Offer, error) {
	logger := slog.Default().With("item", item)

	switch {
	case !c.Enabled():
		logger.Debug("offer filter skipped: no DeepSeek API key", "offers", len(offers))
		return offers, nil
	case strings.TrimSpace(observations) == "":
		logger.Debug("offer filter skipped: the item has no observations", "offers", len(offers))
		return offers, nil
	case len(offers) == 0:
		logger.Debug("offer filter skipped: no offers to filter")
		return offers, nil
	}

	start := time.Now()
	logger.Info("calling DeepSeek to filter offers",
		"model", c.model,
		"offers", len(offers),
		"observations", strings.TrimSpace(observations),
	)

	keep, err := c.keepIndexes(ctx, item, observations, offers)
	if err != nil {
		logger.Warn("DeepSeek filter failed", "error", err, "duration_ms", time.Since(start).Milliseconds())
		return nil, err
	}

	filtered := make([]alerts.Offer, 0, len(keep))
	for _, index := range keep {
		filtered = append(filtered, offers[index])
	}

	logger.Info("DeepSeek filter finished",
		"model", c.model,
		"offers", len(offers),
		"kept", len(filtered),
		"duration_ms", time.Since(start).Milliseconds(),
	)
	return filtered, nil
}

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type chatRequest struct {
	Model          string            `json:"model"`
	Messages       []chatMessage     `json:"messages"`
	Temperature    float64           `json:"temperature"`
	MaxTokens      int               `json:"max_tokens"`
	ResponseFormat map[string]string `json:"response_format"`
	Stream         bool              `json:"stream"`
}

type chatResponse struct {
	Choices []struct {
		Message chatMessage `json:"message"`
	} `json:"choices"`
}

func (c *Client) keepIndexes(ctx context.Context, item, observations string, offers []alerts.Offer) ([]int, error) {
	payload := chatRequest{
		Model: c.model,
		Messages: []chatMessage{
			{Role: "system", Content: systemPrompt},
			{Role: "user", Content: buildUserPrompt(item, observations, offers)},
		},
		Temperature:    0,
		MaxTokens:      300,
		ResponseFormat: map[string]string{"type": "json_object"},
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("encode DeepSeek request: %w", err)
	}

	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("build DeepSeek request: %w", err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+c.apiKey)

	response, err := c.http.Do(request)
	if err != nil {
		return nil, fmt.Errorf("call DeepSeek: %w", err)
	}
	defer response.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("read DeepSeek response: %w", err)
	}
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("DeepSeek returned %d: %s", response.StatusCode, excerpt(raw))
	}

	var decoded chatResponse
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return nil, fmt.Errorf("decode DeepSeek response: %w", err)
	}
	if len(decoded.Choices) == 0 {
		return nil, fmt.Errorf("DeepSeek returned no choices")
	}

	answer := decoded.Choices[0].Message.Content
	keep, err := parseKeep(answer, len(offers))
	if err != nil {
		return nil, err
	}

	slog.Default().Info("DeepSeek answered",
		"item", item,
		"answer", excerpt([]byte(answer)),
		"keep", keep,
	)
	return keep, nil
}

func buildUserPrompt(item, observations string, offers []alerts.Offer) string {
	var builder strings.Builder

	builder.WriteString("Item: ")
	builder.WriteString(item)
	builder.WriteString("\nObservações: ")
	builder.WriteString(strings.TrimSpace(observations))
	builder.WriteString("\nOfertas:\n")

	for index, offer := range offers {
		builder.WriteString(strconv.Itoa(index))
		builder.WriteString(". ")
		builder.WriteString(offer.Description)
		if offer.Unit != "" {
			builder.WriteString(" (")
			builder.WriteString(offer.Unit)
			builder.WriteString(")")
		}
		builder.WriteString(" — R$ ")
		builder.WriteString(strconv.FormatFloat(offer.Price, 'f', 2, 64))
		if offer.Market != "" {
			builder.WriteString(" — ")
			builder.WriteString(offer.Market)
		}
		builder.WriteString("\n")
	}

	return builder.String()
}

// parseKeep decodes the model answer and drops repeated or out-of-range
// indexes, so a hallucinated index never panics the filter.
func parseKeep(content string, offerCount int) ([]int, error) {
	content = strings.TrimSpace(content)
	content = strings.TrimPrefix(content, "```json")
	content = strings.TrimPrefix(content, "```")
	content = strings.TrimSuffix(content, "```")
	content = strings.TrimSpace(content)

	var answer struct {
		Keep []int `json:"keep"`
	}
	if err := json.Unmarshal([]byte(content), &answer); err != nil {
		return nil, fmt.Errorf("decode DeepSeek answer %q: %w", excerpt([]byte(content)), err)
	}

	seen := make(map[int]struct{}, len(answer.Keep))
	keep := make([]int, 0, len(answer.Keep))
	for _, index := range answer.Keep {
		if index < 0 || index >= offerCount {
			continue
		}
		if _, repeated := seen[index]; repeated {
			continue
		}
		seen[index] = struct{}{}
		keep = append(keep, index)
	}

	sort.Ints(keep)
	return keep, nil
}

func excerpt(body []byte) string {
	text := strings.TrimSpace(string(body))
	if len(text) > 200 {
		return text[:200] + "..."
	}
	return text
}
