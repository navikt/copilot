package vertexproxy

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
)

// The agent's body is parsed into closed structs and re-marshalled. Nothing from the raw body is forwarded,
// so unknown fields, duplicate keys and trailing data cannot reach Vertex.
// shortcut: text parts only (no function calling, files or tools), when the agent needs tool calls add reviewed fields here.

type part struct {
	Text *string `json:"text"`
}

type content struct {
	Role  string `json:"role,omitempty"`
	Parts []part `json:"parts"`
}

type thinkingConfig struct {
	ThinkingLevel   string `json:"thinkingLevel,omitempty"`
	IncludeThoughts bool   `json:"includeThoughts,omitempty"`
}

type generationConfig struct {
	Temperature     *float64        `json:"temperature,omitempty"`
	TopP            *float64        `json:"topP,omitempty"`
	TopK            *int            `json:"topK,omitempty"`
	MaxOutputTokens int64           `json:"maxOutputTokens"`
	CandidateCount  int             `json:"candidateCount"`
	StopSequences   []string        `json:"stopSequences,omitempty"`
	ThinkingConfig  *thinkingConfig `json:"thinkingConfig,omitempty"`
}

type inbound struct {
	Contents          []content         `json:"contents"`
	SystemInstruction *content          `json:"systemInstruction"`
	GenerationConfig  *generationConfig `json:"generationConfig"`
	// Zero data retention: Grounding with Google Search and retrieval keep query logs at Google for up to three days,
	// and cached content stores prompts. Named only so they are refused explicitly, in any casing (encoding/json matches
	// keys case-insensitively), even if DisallowUnknownFields is ever relaxed. Any tools entry is refused, not only grounding.
	Tools         json.RawMessage `json:"tools"`
	ToolConfig    json.RawMessage `json:"toolConfig"`
	CachedContent json.RawMessage `json:"cachedContent"`
}

type outbound struct {
	Contents          []content         `json:"contents"`
	SystemInstruction *content          `json:"systemInstruction,omitempty"`
	GenerationConfig  generationConfig  `json:"generationConfig"`
	Labels            map[string]string `json:"labels"`
}

var errBadRequest = errors.New("bad request")

// buildOutbound validates the body and returns the bytes to send. maxOut is both the clamp and the reservation bound.
func buildOutbound(body []byte, team string, maxOut int64) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	var in inbound
	if err := dec.Decode(&in); err != nil {
		return nil, errBadRequest
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) { // single root value
		return nil, errBadRequest
	}
	if in.Tools != nil || in.ToolConfig != nil || in.CachedContent != nil {
		return nil, errBadRequest
	}
	if len(in.Contents) == 0 || !partsOK(in.Contents) || (in.SystemInstruction != nil && !partsOK([]content{*in.SystemInstruction})) {
		return nil, errBadRequest
	}
	gc := generationConfig{MaxOutputTokens: maxOut, CandidateCount: 1}
	if g := in.GenerationConfig; g != nil {
		if g.MaxOutputTokens < 0 || g.CandidateCount < 0 || g.CandidateCount > 1 || len(g.StopSequences) > 5 {
			return nil, errBadRequest
		}
		if g.MaxOutputTokens > 0 && g.MaxOutputTokens < maxOut {
			gc.MaxOutputTokens = g.MaxOutputTokens
		}
		gc.Temperature, gc.TopP, gc.TopK, gc.StopSequences = g.Temperature, g.TopP, g.TopK, g.StopSequences
		if t := g.ThinkingConfig; t != nil {
			switch t.ThinkingLevel {
			case "", "LOW", "MEDIUM", "HIGH":
			default:
				return nil, errBadRequest
			}
			gc.ThinkingConfig = t
		}
	}
	return json.Marshal(outbound{in.Contents, in.SystemInstruction, gc, map[string]string{"team": team}})
}

func partsOK(cs []content) bool {
	for _, c := range cs {
		if c.Role != "" && c.Role != "user" && c.Role != "model" {
			return false
		}
		if len(c.Parts) == 0 {
			return false
		}
		for _, p := range c.Parts {
			if p.Text == nil {
				return false
			}
		}
	}
	return true
}
