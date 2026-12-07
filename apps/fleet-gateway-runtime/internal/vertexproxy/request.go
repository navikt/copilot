package vertexproxy

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// The agent's body is parsed into closed structs and re-marshalled. Nothing from the raw body is forwarded,
// so unknown fields, duplicate keys and trailing data cannot reach Vertex.
// Function calling is allowed in dev (owner, 7 Dec, #3369): declarations, calls, responses and thought signatures.
// Files, inline data, executable code and every non-function tool stay out.

type functionCall struct {
	ID   string          `json:"id,omitempty"`
	Name string          `json:"name"`
	Args json.RawMessage `json:"args,omitempty"`
}

type functionResponse struct {
	ID       string          `json:"id,omitempty"`
	Name     string          `json:"name"`
	Response json.RawMessage `json:"response"`
}

type part struct {
	Text             *string           `json:"text,omitempty"`
	Thought          bool              `json:"thought,omitempty"`
	FunctionCall     *functionCall     `json:"functionCall,omitempty"`
	FunctionResponse *functionResponse `json:"functionResponse,omitempty"`
	// ThoughtSignature is opaque to us and must reach Vertex byte for byte, or the next turn fails.
	ThoughtSignature string `json:"thoughtSignature,omitempty"`
}

type functionDeclaration struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
}

type tool struct {
	FunctionDeclarations []functionDeclaration `json:"functionDeclarations"`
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
	Tools             []tool            `json:"tools,omitempty"`
	SystemInstruction *content          `json:"systemInstruction,omitempty"`
	GenerationConfig  generationConfig  `json:"generationConfig"`
	Labels            map[string]string `json:"labels"`
}

var errBadRequest = errors.New("bad request")

// buildOutbound validates the body and returns the bytes to send. maxOut is both the clamp and the reservation bound.
// outboundSlack covers what the proxy adds to a body (generationConfig, labels).
// Re-encoding grows the rest only through invalid UTF-8 (refused) and U+2028/U+2029 (3 to 6 bytes), bounded before decoding.
const outboundSlack = 1 << 10

func buildOutbound(body []byte, team string, maxOut, maxBytes int64) ([]byte, error) {
	if !utf8.Valid(body) {
		return nil, errBadRequest
	}
	if int64(len(body))+3*int64(bytes.Count(body, []byte("\u2028"))+bytes.Count(body, []byte("\u2029"))) > maxBytes+outboundSlack {
		return nil, errBadRequest
	}
	if !countOK(body) {
		return nil, errBadRequest
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	var in inbound
	if err := dec.Decode(&in); err != nil {
		return nil, errBadRequest
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) { // single root value
		return nil, errBadRequest
	}
	if in.ToolConfig != nil || in.CachedContent != nil {
		return nil, errBadRequest
	}
	var tools []tool
	if in.Tools != nil {
		var err error
		if tools, err = parseTools(in.Tools); err != nil {
			return nil, err
		}
	}
	if len(in.Contents) == 0 || !partsOK(in.Contents) || (in.SystemInstruction != nil && !systemOK(*in.SystemInstruction)) {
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
	// No HTML escaping: json.Marshal turns each <, > and & into six bytes, so a body within the limit could grow sixfold.
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(outbound{in.Contents, tools, in.SystemInstruction, gc, map[string]string{"team": team}}); err != nil {
		return nil, err
	}
	out := bytes.TrimSuffix(b.Bytes(), []byte("\n"))
	if int64(len(out)) > maxBytes+outboundSlack {
		return nil, errBadRequest
	}
	return out, nil
}

var (
	fnNameRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]{0,63}$`)
	callIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]{0,128}$`)
	// Base64 alphabets only, so the value cannot change on the way out.
	signatureRe = regexp.MustCompile(`^[A-Za-z0-9+/=_-]+$`) // length is bounded by MaxBodyBytes
)

const maxDeclarations = 128

// maxParts bounds the parsed size of a body: 4 MiB of tiny parts parses into about 80 MiB of structs.
const maxParts = 2048

const maxSystemParts = 64

// parseTools accepts only a non-empty list of function declarations. Every other tool kind (googleSearch,
// retrieval, codeExecution, urlContext, ...) is an unknown field and refused.
func parseTools(raw json.RawMessage) ([]tool, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var ts []tool
	if err := dec.Decode(&ts); err != nil || len(ts) == 0 {
		return nil, errBadRequest
	}
	n := 0
	for _, t := range ts {
		if len(t.FunctionDeclarations) == 0 {
			return nil, errBadRequest
		}
		for _, d := range t.FunctionDeclarations {
			n++
			if !fnNameRe.MatchString(d.Name) || len(d.Description) > 4096 || (d.Parameters != nil && !isObject(d.Parameters)) {
				return nil, errBadRequest
			}
		}
	}
	if n > maxDeclarations {
		return nil, errBadRequest
	}
	return ts, nil
}

// isObject: raw is valid JSON already (it was decoded), so the first byte decides; no map is built.
func isObject(raw json.RawMessage) bool {
	b := bytes.TrimLeft(raw, " \t\r\n")
	return len(b) > 0 && b[0] == '{'
}

// maxElements bounds the array elements that decode into structs: contents, parts, system parts, tools,
// declarations and stop sequences. The per-field limits are checked after decoding.
const maxElements = 2*maxParts + maxSystemParts + 2*maxDeclarations + 16

// rawKeys hold JSON kept as bytes (json.RawMessage), so their elements build no structs and are not counted.
// encoding/json matches keys case-insensitively, so this does too.
var rawKeys = []string{"args", "response", "parameters", "toolConfig", "cachedContent"}

// countOK walks the body as a token stream before it is decoded and refuses it when the struct-backed arrays
// hold more than maxElements values, so a rejected body cannot allocate a parse tree first.
func countOK(body []byte) bool {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber() // a float64 conversion would refuse valid numbers such as 1e400 inside raw subtrees
	var stack []json.Delim
	raw, n := 0, 0 // raw: depth of the raw subtree being skipped, 0 outside one
	key, pending := false, false
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return len(stack) == 0
		}
		if err != nil || len(stack) > 10_000 {
			return false
		}
		d, isDelim := tok.(json.Delim)
		if isDelim && (d == '}' || d == ']') {
			stack = stack[:len(stack)-1]
			if len(stack) < raw {
				raw = 0
			}
			key = len(stack) > 0 && stack[len(stack)-1] == '{'
			continue
		}
		inObject := len(stack) > 0 && stack[len(stack)-1] == '{'
		if inObject && key {
			key = false
			if raw == 0 && slices.ContainsFunc(rawKeys, func(k string) bool { return strings.EqualFold(k, tok.(string)) }) {
				pending = true
			}
			continue
		}
		if raw == 0 && len(stack) > 0 && stack[len(stack)-1] == '[' {
			if n++; n > maxElements {
				return false
			}
		}
		if isDelim {
			stack = append(stack, d)
			if pending {
				raw = len(stack)
			}
			key = d == '{'
		} else {
			key = inObject
		}
		pending = false
	}
}

// systemOK: no role and plain text only. Tool fields, thoughts and signatures belong in the turns.
func systemOK(c content) bool {
	if c.Role != "" || len(c.Parts) == 0 || len(c.Parts) > maxSystemParts {
		return false
	}
	for _, p := range c.Parts {
		if p.Text == nil || p.Thought || p.ThoughtSignature != "" || p.FunctionCall != nil || p.FunctionResponse != nil {
			return false
		}
	}
	return true
}

// signatureOK: base64 in one of the four encodings, checked by decoding; the original string is what we forward.
func signatureOK(s string) bool {
	if !signatureRe.MatchString(s) {
		return false
	}
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.URLEncoding, base64.RawStdEncoding, base64.RawURLEncoding} {
		if _, err := enc.DecodeString(s); err == nil {
			return true
		}
	}
	return false
}

func partsOK(cs []content) bool {
	n := 0
	for _, c := range cs {
		if n += len(c.Parts); n > maxParts {
			return false
		}
		if c.Role != "" && c.Role != "user" && c.Role != "model" {
			return false
		}
		if len(c.Parts) == 0 {
			return false
		}
		for _, p := range c.Parts {
			if !partOK(c.Role, p) {
				return false
			}
		}
	}
	return true
}

// partOK: at most one payload per part. Calls come from the model, responses from the user side,
// and signatures and thoughts only on model parts, as Vertex returned them. A model part may carry only a
// signature, since proto3 JSON drops an empty thought text.
func partOK(role string, p part) bool {
	kinds := 0
	for _, set := range []bool{p.Text != nil, p.FunctionCall != nil, p.FunctionResponse != nil} {
		if set {
			kinds++
		}
	}
	switch {
	case kinds > 1, kinds == 0 && (role != "model" || p.ThoughtSignature == ""):
		return false
	case (p.ThoughtSignature != "" || p.Thought) && role != "model":
		return false
	case p.ThoughtSignature != "" && !signatureOK(p.ThoughtSignature):
		return false
	case p.Thought && p.FunctionCall != nil, p.Thought && p.FunctionResponse != nil:
		return false
	case p.FunctionCall != nil:
		return role == "model" && fnNameRe.MatchString(p.FunctionCall.Name) && callIDRe.MatchString(p.FunctionCall.ID) && (p.FunctionCall.Args == nil || isObject(p.FunctionCall.Args))
	case p.FunctionResponse != nil:
		return role == "user" && fnNameRe.MatchString(p.FunctionResponse.Name) && callIDRe.MatchString(p.FunctionResponse.ID) && isObject(p.FunctionResponse.Response)
	}
	return true
}
