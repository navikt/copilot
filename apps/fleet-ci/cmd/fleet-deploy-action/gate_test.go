package main

import (
	"strconv"
	"strings"
	"testing"
	"unicode"
)

const (
	fleetGate = "${{ (github.event_name == 'push' || github.event_name == 'workflow_dispatch' || (github.event_name == 'pull_request' && github.event.pull_request.head.repo.id && github.event.pull_request.head.repo.id == github.event.repository.id)) && !startsWith(github.head_ref, 'fleet/') }}"
	forkGate  = "${{ github.event_name == 'pull_request' && (!github.event.pull_request.head.repo.id || github.event.pull_request.head.repo.id != github.event.repository.id) }}"
)

// evalGate evaluates the subset of GitHub expression syntax the gates use,
// with GitHub's rules: missing properties are null, == across types compares
// as numbers (null is 0), strings compare case-insensitively.
func evalGate(t *testing.T, expr string, ctx map[string]any) bool {
	t.Helper()
	expr = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(expr), "${{"), "}}"))
	p := &gateParser{toks: tokenize(t, expr), ctx: ctx}
	v := p.or()
	if p.i != len(p.toks) {
		t.Fatalf("trailing tokens in %q", expr)
	}
	return truthy(v)
}

func tokenize(t *testing.T, s string) []string {
	var toks []string
	for i := 0; i < len(s); {
		c := rune(s[i])
		switch {
		case c == ' ':
			i++
		case c == '\'':
			j := strings.IndexByte(s[i+1:], '\'')
			if j < 0 {
				t.Fatal("unterminated string")
			}
			toks = append(toks, s[i:i+j+2])
			i += j + 2
		case strings.HasPrefix(s[i:], "==") || strings.HasPrefix(s[i:], "!=") || strings.HasPrefix(s[i:], "&&") || strings.HasPrefix(s[i:], "||"):
			toks = append(toks, s[i:i+2])
			i += 2
		case strings.ContainsRune("!(),", c):
			toks = append(toks, string(c))
			i++
		case unicode.IsLetter(c) || c == '_':
			j := i
			for j < len(s) && (unicode.IsLetter(rune(s[j])) || unicode.IsDigit(rune(s[j])) || strings.ContainsRune("._-", rune(s[j]))) {
				j++
			}
			toks = append(toks, s[i:j])
			i = j
		default:
			t.Fatalf("unexpected %q", c)
		}
	}
	return toks
}

type gateParser struct {
	toks []string
	i    int
	ctx  map[string]any
}

func (p *gateParser) peek() string {
	if p.i < len(p.toks) {
		return p.toks[p.i]
	}
	return ""
}

func (p *gateParser) next() string { s := p.peek(); p.i++; return s }

func (p *gateParser) or() any {
	v := p.and()
	for p.peek() == "||" {
		p.next()
		r := p.and()
		if !truthy(v) {
			v = r
		}
	}
	return v
}

func (p *gateParser) and() any {
	v := p.cmp()
	for p.peek() == "&&" {
		p.next()
		r := p.cmp()
		if truthy(v) {
			v = r
		}
	}
	return v
}

func (p *gateParser) cmp() any {
	v := p.unary()
	for p.peek() == "==" || p.peek() == "!=" {
		op := p.next()
		eq := equal(v, p.unary())
		v = eq == (op == "==")
	}
	return v
}

func (p *gateParser) unary() any {
	switch tok := p.next(); {
	case tok == "!":
		return !truthy(p.unary())
	case tok == "(":
		v := p.or()
		p.next()
		return v
	case strings.HasPrefix(tok, "'"):
		return tok[1 : len(tok)-1]
	case tok == "startsWith":
		p.next()
		a := p.or()
		p.next()
		b := p.or()
		p.next()
		as, _ := a.(string)
		bs, _ := b.(string)
		return strings.HasPrefix(strings.ToLower(as), strings.ToLower(bs))
	default:
		var cur any = p.ctx
		for _, part := range strings.Split(tok, ".") {
			m, ok := cur.(map[string]any)
			if !ok {
				return nil
			}
			cur = m[part]
		}
		return cur
	}
}

func truthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case string:
		return x != ""
	case float64:
		return x != 0
	}
	return true
}

func num(v any) float64 {
	switch x := v.(type) {
	case nil:
		return 0
	case bool:
		if x {
			return 1
		}
		return 0
	case float64:
		return x
	case string:
		f, err := strconv.ParseFloat(x, 64)
		if err != nil {
			return -1e308 // NaN never equals anything; distinct sentinel is enough here
		}
		return f
	}
	return -1.5e308
}

func equal(a, b any) bool {
	as, aok := a.(string)
	bs, bok := b.(string)
	if aok && bok {
		return strings.EqualFold(as, bs)
	}
	return num(a) == num(b)
}

func gateCtx(event string, repoID any, head map[string]any, headRef string) map[string]any {
	ev := map[string]any{"repository": map[string]any{"id": repoID}}
	if head != nil || strings.HasPrefix(event, "pull_request") {
		ev["pull_request"] = map[string]any{"head": head}
	}
	return map[string]any{"github": map[string]any{"event_name": event, "head_ref": headRef, "event": ev}}
}

func TestGates(t *testing.T) {
	same := map[string]any{"repo": map[string]any{"id": 7.0, "fork": false}}
	fork := map[string]any{"repo": map[string]any{"id": 9.0, "fork": true}}
	forkFlagLies := map[string]any{"repo": map[string]any{"id": 9.0, "fork": false}}
	noRepo := map[string]any{"repo": nil}
	for name, tc := range map[string]struct {
		ctx          map[string]any
		fleet, short bool
	}{
		"push":                 {gateCtx("push", 7.0, nil, ""), true, false},
		"dispatch":             {gateCtx("workflow_dispatch", 7.0, nil, ""), true, false},
		"pr same repo":         {gateCtx("pull_request", 7.0, same, "feature"), true, false},
		"pr agent branch":      {gateCtx("pull_request", 7.0, same, "fleet/x"), false, false},
		"pr fork":              {gateCtx("pull_request", 7.0, fork, "main"), false, true},
		"pr other repo id":     {gateCtx("pull_request", 7.0, forkFlagLies, "main"), false, true},
		"pr missing head repo": {gateCtx("pull_request", 7.0, noRepo, "main"), false, true},
		"pr missing head":      {gateCtx("pull_request", 7.0, nil, "main"), false, true},
		"pr both ids missing":  {gateCtx("pull_request", nil, noRepo, "main"), false, true},
		"pr head id zero":      {gateCtx("pull_request", 0.0, map[string]any{"repo": map[string]any{"id": 0.0}}, "main"), false, true},
		"pull_request_target":  {gateCtx("pull_request_target", 7.0, same, "feature"), false, false},
		"workflow_run":         {gateCtx("workflow_run", 7.0, nil, ""), false, false},
	} {
		t.Run(name, func(t *testing.T) {
			if got := evalGate(t, fleetGate, tc.ctx); got != tc.fleet {
				t.Errorf("fleet gate = %v, want %v", got, tc.fleet)
			}
			if got := evalGate(t, forkGate, tc.ctx); got != tc.short {
				t.Errorf("fork-notice gate = %v, want %v", got, tc.short)
			}
		})
	}
}
