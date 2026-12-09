package github

import (
	"bytes"
	"context"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/navikt/copilot/apps/copilot-api/internal/cache"
)

// Client is a GitHub App client for the org.
type Client struct {
	httpClient     *http.Client
	org            string
	appID          string
	privateKey     *rsa.PrivateKey
	installationID string
	token          string
	tokenExpiry    time.Time
	tokenMu        sync.Mutex
	samlCache      *cache.Cache // email→GitHub username cache
	memberCache    *cache.Cache // lower-cased login→active org member (bool)
	repoCache      *cache.Cache // lower-cased owner/name→*Repository, or repoNotFound
}

// New returns a client authenticated as the GitHub App installation.
func New(org, appID, privateKey, installationID string) (*Client, error) {
	if appID == "" || privateKey == "" || installationID == "" {
		return nil, errors.New("GitHub App configuration incomplete")
	}

	privateKeyPEM := normalizePrivateKeyPEM(privateKey)
	block, _ := pem.Decode([]byte(privateKeyPEM))
	if block == nil {
		return nil, errors.New("failed to parse PEM block containing the key")
	}

	key, err := x509.ParsePKCS1PrivateKey(block.Bytes)
	if err != nil {
		// Try PKCS8 format
		parsedKey, err2 := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err2 != nil {
			return nil, fmt.Errorf("failed to parse private key: %w (PKCS1: %v)", err2, err)
		}
		var ok bool
		key, ok = parsedKey.(*rsa.PrivateKey)
		if !ok {
			return nil, errors.New("private key is not RSA")
		}
	}

	return &Client{
		httpClient:     &http.Client{Timeout: 30 * time.Second},
		org:            org,
		appID:          appID,
		privateKey:     key,
		installationID: installationID,
		samlCache:      cache.New(10 * time.Minute),
		memberCache:    cache.New(time.Minute),
		repoCache:      cache.New(repoTTL),
	}, nil
}

func normalizePrivateKeyPEM(key string) string {
	normalized := strings.TrimSpace(key)
	if strings.Contains(normalized, `\n`) {
		normalized = strings.ReplaceAll(normalized, `\n`, "\n")
	}
	return normalized
}

// generateJWT creates a GitHub App JWT
func (g *Client) generateJWT() (string, error) {
	now := time.Now()
	claims := jwt.RegisteredClaims{
		IssuedAt:  jwt.NewNumericDate(now.Add(-60 * time.Second)),
		ExpiresAt: jwt.NewNumericDate(now.Add(10 * time.Minute)),
		Issuer:    g.appID,
	}

	token := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	return token.SignedString(g.privateKey)
}

// InstallationToken gets an installation access token
func (g *Client) InstallationToken(ctx context.Context) (string, error) {
	g.tokenMu.Lock()
	defer g.tokenMu.Unlock()

	// Return cached token if still valid
	if g.token != "" && time.Now().Before(g.tokenExpiry) {
		return g.token, nil
	}

	jwtToken, err := g.generateJWT()
	if err != nil {
		return "", fmt.Errorf("generate JWT: %w", err)
	}

	url := fmt.Sprintf("https://api.github.com/app/installations/%s/access_tokens", g.installationID)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, nil)
	if err != nil {
		return "", fmt.Errorf("create request: %w", err)
	}

	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("Authorization", "Bearer "+jwtToken)
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")

	resp, err := g.httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("execute request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusCreated {
		return "", fmt.Errorf("GitHub API returned %d", resp.StatusCode)
	}

	var result struct {
		Token     string    `json:"token"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&result); err != nil {
		return "", fmt.Errorf("decode response: %w", err)
	}

	// Cache token with 5min buffer before expiry
	g.token = result.Token
	g.tokenExpiry = result.ExpiresAt.Add(-5 * time.Minute)

	return result.Token, nil
}

// CopilotBilling represents GitHub Copilot billing data
type CopilotBilling struct {
	SeatBreakdown struct {
		Total               int `json:"total"`
		AddedThisCycle      int `json:"added_this_cycle"`
		PendingInvitation   int `json:"pending_invitation"`
		PendingCancellation int `json:"pending_cancellation"`
		ActiveThisCycle     int `json:"active_this_cycle"`
		InactiveThisCycle   int `json:"inactive_this_cycle"`
	} `json:"seat_breakdown"`
	SeatManagementSetting string `json:"seat_management_setting,omitempty"`
	IDEChat               string `json:"ide_chat,omitempty"`
	PlatformChat          string `json:"platform_chat,omitempty"`
	CLI                   string `json:"cli,omitempty"`
	PublicCodeSuggestions string `json:"public_code_suggestions,omitempty"`
}

// setAuthHeaders sets the required auth headers for GitHub API requests
func (g *Client) setAuthHeaders(req *http.Request) error {
	token, err := g.InstallationToken(req.Context())
	if err != nil {
		return fmt.Errorf("get installation token: %w", err)
	}

	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	return nil
}

func (g *Client) GetCopilotBilling(ctx context.Context) (*CopilotBilling, error) {
	token, err := g.InstallationToken(ctx)
	if err != nil {
		return nil, fmt.Errorf("get installation token: %w", err)
	}

	url := fmt.Sprintf("https://api.github.com/orgs/%s/copilot/billing", g.org)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}

	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")

	resp, err := g.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("execute request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		slog.Error("GitHub API error", "status", resp.StatusCode)
		return nil, fmt.Errorf("GitHub API returned %d", resp.StatusCode)
	}

	var billing CopilotBilling
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&billing); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}

	return &billing, nil
}

// AssignResult represents the result of assigning a seat
type AssignResult struct {
	SeatsCreated int `json:"seats_created"`
}

// UnassignResult represents the result of unassigning a seat
type UnassignResult struct {
	SeatsCancelled int `json:"seats_cancelled"`
}

// CopilotSeat represents a user's Copilot seat data
type CopilotSeat struct {
	CreatedAt               string  `json:"created_at"`
	UpdatedAt               string  `json:"updated_at,omitempty"`
	PendingCancellationDate *string `json:"pending_cancellation_date,omitempty"`
	LastActivityAt          *string `json:"last_activity_at,omitempty"`
	LastActivityEditor      *string `json:"last_activity_editor,omitempty"`
	PlanType                string  `json:"plan_type,omitempty"`
}

// GetCopilotSeat fetches a user's Copilot seat data
func (g *Client) GetCopilotSeat(ctx context.Context, username string) (*CopilotSeat, error) {
	url := fmt.Sprintf("https://api.github.com/orgs/%s/members/%s/copilot", g.org, username)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}

	if err := g.setAuthHeaders(req); err != nil {
		return nil, err
	}

	resp, err := g.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("execute request: %T", err) // *url.Error names the URL, and so the login
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		// User doesn't have a seat
		return nil, nil
	}

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GitHub API returned %d", resp.StatusCode)
	}

	var seat CopilotSeat
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&seat); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}

	return &seat, nil
}

// AssignUserToCopilot assigns a Copilot seat to a user
func (g *Client) AssignUserToCopilot(ctx context.Context, username string) (*AssignResult, error) {
	url := fmt.Sprintf("https://api.github.com/orgs/%s/copilot/billing/selected_users", g.org)

	body := map[string]interface{}{
		"selected_usernames": []string{username},
	}
	jsonBody, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("marshal request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(jsonBody))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}

	if err := g.setAuthHeaders(req); err != nil {
		return nil, err
	}

	resp, err := g.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("execute request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		return nil, fmt.Errorf("GitHub API returned %d", resp.StatusCode)
	}

	var result struct {
		SeatsCreated int `json:"seats_created"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&result); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}

	return &AssignResult{SeatsCreated: result.SeatsCreated}, nil
}

// UnassignUserFromCopilot removes a Copilot seat from a user
func (g *Client) UnassignUserFromCopilot(ctx context.Context, username string) (*UnassignResult, error) {
	url := fmt.Sprintf("https://api.github.com/orgs/%s/copilot/billing/selected_users", g.org)

	body := map[string]interface{}{
		"selected_usernames": []string{username},
	}
	jsonBody, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("marshal request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, url, bytes.NewReader(jsonBody))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}

	if err := g.setAuthHeaders(req); err != nil {
		return nil, err
	}

	resp, err := g.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("execute request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GitHub API returned %d", resp.StatusCode)
	}

	var result struct {
		SeatsCancelled int `json:"seats_cancelled"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&result); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}

	return &UnassignResult{SeatsCancelled: result.SeatsCancelled}, nil
}

// GetUsernameBySamlIdentity looks up a GitHub username by SAML identity using GraphQL.
// Results are cached for 10 minutes to avoid repeated GraphQL calls for the same identity.
func (g *Client) GetUsernameBySamlIdentity(ctx context.Context, identity string) (string, error) {
	cacheKey := "saml_" + strings.ToLower(identity)
	if cached, ok := g.samlCache.Get(cacheKey); ok {
		return cached.(string), nil
	}

	query := `
		query($organization: String!, $identity: String!) {
			organization(login: $organization) {
				samlIdentityProvider {
					externalIdentities(first: 1, userName: $identity) {
						edges {
							node {
								user {
									login
								}
							}
						}
					}
				}
			}
		}
	`

	variables := map[string]interface{}{
		"organization": g.org,
		"identity":     identity,
	}

	reqBody := map[string]interface{}{
		"query":     query,
		"variables": variables,
	}

	jsonBody, err := json.Marshal(reqBody)
	if err != nil {
		return "", fmt.Errorf("marshal request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.github.com/graphql", bytes.NewReader(jsonBody))
	if err != nil {
		return "", fmt.Errorf("create request: %w", err)
	}

	if err := g.setAuthHeaders(req); err != nil {
		return "", err
	}

	resp, err := g.httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("execute request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("GitHub API returned %d", resp.StatusCode)
	}

	var result struct {
		Data struct {
			Organization struct {
				SAMLIdentityProvider *struct {
					ExternalIdentities struct {
						Edges []struct {
							Node struct {
								User *struct {
									Login string `json:"login"`
								} `json:"user"`
							} `json:"node"`
						} `json:"edges"`
					} `json:"externalIdentities"`
				} `json:"samlIdentityProvider"`
			} `json:"organization"`
		} `json:"data"`
		Errors []json.RawMessage `json:"errors"`
	}

	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&result); err != nil {
		return "", fmt.Errorf("decode response: %w", err)
	}

	if len(result.Errors) > 0 || result.Data.Organization.SAMLIdentityProvider == nil {
		return "", errors.New("no access to the org's SAML identities")
	}

	edges := result.Data.Organization.SAMLIdentityProvider.ExternalIdentities.Edges
	if len(edges) > 0 && edges[0].Node.User != nil {
		username := edges[0].Node.User.Login
		g.samlCache.Set(cacheKey, username)
		return username, nil
	}

	// Cache empty result with shorter TTL to avoid hammering for non-existent users
	g.samlCache.SetWithTTL(cacheKey, "", 5*time.Minute)
	return "", nil
}

// PremiumRequestUsage represents GitHub premium request usage for an organization
type PremiumRequestUsage struct {
	TimePeriod   BillingTimePeriod  `json:"timePeriod"`
	Organization string             `json:"organization"`
	UsageItems   []PremiumUsageItem `json:"usageItems"`
}

// BillingTimePeriod represents a billing period (year, month, optional day)
type BillingTimePeriod struct {
	Year  int `json:"year"`
	Month int `json:"month,omitempty"`
	Day   int `json:"day,omitempty"`
}

// PremiumUsageItem represents a single premium request usage item
type PremiumUsageItem struct {
	Product          string  `json:"product"`
	SKU              string  `json:"sku"`
	Model            string  `json:"model"`
	UnitType         string  `json:"unitType"`
	PricePerUnit     float64 `json:"pricePerUnit"`
	GrossQuantity    int     `json:"grossQuantity"`
	GrossAmount      float64 `json:"grossAmount"`
	DiscountQuantity int     `json:"discountQuantity"`
	DiscountAmount   float64 `json:"discountAmount"`
	NetQuantity      int     `json:"netQuantity"`
	NetAmount        float64 `json:"netAmount"`
}

// parseTimePeriod parses a time period string (format: "YYYY-MM" or "YYYY") into a BillingTimePeriod
func parseTimePeriod(period string) (BillingTimePeriod, error) {
	tp := BillingTimePeriod{}
	parts := strings.Split(period, "-")

	if len(parts) < 1 {
		return tp, errors.New("invalid time period format")
	}

	year, err := strconv.Atoi(parts[0])
	if err != nil {
		return tp, fmt.Errorf("invalid year: %w", err)
	}
	tp.Year = year

	if len(parts) >= 2 {
		month, err := strconv.Atoi(parts[1])
		if err != nil || month < 1 || month > 12 {
			return tp, fmt.Errorf("invalid month: %w", err)
		}
		tp.Month = month
	}

	if len(parts) >= 3 {
		day, err := strconv.Atoi(parts[2])
		if err != nil || day < 1 || day > 31 {
			return tp, fmt.Errorf("invalid day: %w", err)
		}
		tp.Day = day
	}

	return tp, nil
}

// GetPremiumRequestUsage fetches premium request usage for an organization
func (g *Client) GetPremiumRequestUsage(ctx context.Context, org string, year, month int) (*PremiumRequestUsage, error) {
	token, err := g.InstallationToken(ctx)
	if err != nil {
		return nil, fmt.Errorf("get installation token: %w", err)
	}

	url := fmt.Sprintf("https://api.github.com/orgs/%s/settings/billing/premium_request/usage", org)
	if year > 0 {
		url += fmt.Sprintf("?year=%d", year)
		if month > 0 {
			url += fmt.Sprintf("&month=%d", month)
		}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}

	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")

	resp, err := g.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("execute request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GitHub API returned %d", resp.StatusCode)
	}

	var result struct {
		TimePeriod   string `json:"time_period"`
		Organization string `json:"organization"`
		UsageItems   []struct {
			Product          string  `json:"product"`
			SKU              string  `json:"sku"`
			Model            string  `json:"model"`
			UnitType         string  `json:"unit_type"`
			PricePerUnit     float64 `json:"price_per_unit"`
			GrossQuantity    int     `json:"gross_quantity"`
			GrossAmount      float64 `json:"gross_amount"`
			DiscountQuantity int     `json:"discount_quantity"`
			DiscountAmount   float64 `json:"discount_amount"`
			NetQuantity      int     `json:"net_quantity"`
			NetAmount        float64 `json:"net_amount"`
		} `json:"usage_items"`
	}

	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&result); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}

	// Parse timePeriod string (format: "YYYY-MM" or "YYYY" or similar)
	timePeriod, err := parseTimePeriod(result.TimePeriod)
	if err != nil {
		return nil, fmt.Errorf("parse time period: %w", err)
	}

	usage := &PremiumRequestUsage{
		TimePeriod:   timePeriod,
		Organization: result.Organization,
		UsageItems:   make([]PremiumUsageItem, len(result.UsageItems)),
	}

	for i, item := range result.UsageItems {
		usage.UsageItems[i] = PremiumUsageItem{
			Product:          item.Product,
			SKU:              item.SKU,
			Model:            item.Model,
			UnitType:         item.UnitType,
			PricePerUnit:     item.PricePerUnit,
			GrossQuantity:    item.GrossQuantity,
			GrossAmount:      item.GrossAmount,
			DiscountQuantity: item.DiscountQuantity,
			DiscountAmount:   item.DiscountAmount,
			NetQuantity:      item.NetQuantity,
			NetAmount:        item.NetAmount,
		}
	}

	return usage, nil
}

// Contributor represents a repository contributor
type Contributor struct {
	Login     string `json:"login"`
	AvatarURL string `json:"avatarUrl"`
}

// ErrOwnerNotAllowed is returned when a contributors lookup names an owner
// other than the configured org: the installation token must not be spent on
// repositories outside it.
var ErrOwnerNotAllowed = errors.New("owner is not the configured organization")

// GetRepositoryContributors fetches contributors for repository paths via REST API
func (g *Client) GetRepositoryContributors(ctx context.Context, owner, repo string, paths []string) ([]Contributor, error) {
	if !strings.EqualFold(owner, g.org) {
		return nil, ErrOwnerNotAllowed
	}
	token, err := g.InstallationToken(ctx)
	if err != nil {
		return nil, fmt.Errorf("get installation token: %w", err)
	}

	seen := make(map[string]bool)
	var contributors []Contributor

	for _, path := range paths {
		encodedPath := url.QueryEscape(strings.TrimSpace(path))
		apiURL := fmt.Sprintf("https://api.github.com/repos/%s/%s/commits?path=%s&per_page=100",
			url.PathEscape(owner), url.PathEscape(repo), encodedPath)

		req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
		if err != nil {
			return nil, fmt.Errorf("create request: %w", err)
		}

		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Accept", "application/vnd.github+json")
		req.Header.Set("X-GitHub-Api-Version", "2022-11-28")

		resp, err := g.httpClient.Do(req)
		if err != nil {
			return nil, fmt.Errorf("execute request: %w", err)
		}

		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			return nil, fmt.Errorf("GitHub API returned %d for path %s", resp.StatusCode, path)
		}

		var commits []struct {
			Author *struct {
				Login     string `json:"login"`
				Type      string `json:"type"`
				AvatarURL string `json:"avatar_url"`
			} `json:"author"`
		}

		if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&commits); err != nil {
			resp.Body.Close()
			return nil, fmt.Errorf("decode response: %w", err)
		}
		resp.Body.Close()

		for _, commit := range commits {
			if commit.Author == nil || commit.Author.Login == "" {
				continue
			}

			login := commit.Author.Login
			// Skip bot accounts
			if commit.Author.Type == "Bot" || strings.HasSuffix(login, "[bot]") {
				continue
			}

			if !seen[login] {
				seen[login] = true
				avatarURL := commit.Author.AvatarURL
				if avatarURL == "" {
					// Fallback if avatar_url not provided
					avatarURL = fmt.Sprintf("https://github.com/%s.png", login)
				}
				contributors = append(contributors, Contributor{
					Login:     login,
					AvatarURL: avatarURL,
				})
			}
		}
	}

	return contributors, nil
}

// ErrNoSAMLIdentity means the GitHub account has no SAML SSO identity in the
// org, so no Nav e-mail can be found for it.
var ErrNoSAMLIdentity = errors.New("no SAML identity linked to this GitHub account")

// GetSamlNameIDByLogin returns the nameId (the Nav e-mail) of login's SAML
// SSO identity in the org, for current members only. It is the reverse of
// GetUsernameBySamlIdentity. The answer is personal data, used only by
// copilot-survey for its dedup hash, so it is neither cached nor logged.
func (g *Client) GetSamlNameIDByLogin(ctx context.Context, login string) (string, error) {
	query := `query($org: String!, $login: String!) {
		organization(login: $org) { samlIdentityProvider { externalIdentities(first: 1, login: $login, membersOnly: true) {
			nodes { samlIdentity { nameId } user { login } } } } } }`
	payload, err := json.Marshal(map[string]any{"query": query, "variables": map[string]string{"org": g.org, "login": login}})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.github.com/graphql", bytes.NewReader(payload))
	if err != nil {
		return "", err
	}
	if err := g.setAuthHeaders(req); err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := g.httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("GitHub API returned %d", resp.StatusCode)
	}
	var out struct {
		Data struct {
			Organization struct {
				SAMLIdentityProvider *struct {
					ExternalIdentities struct {
						Nodes []struct {
							SAMLIdentity *struct {
								NameID string `json:"nameId"`
							} `json:"samlIdentity"`
							User *struct {
								Login string `json:"login"`
							} `json:"user"`
						} `json:"nodes"`
					} `json:"externalIdentities"`
				} `json:"samlIdentityProvider"`
			} `json:"organization"`
		} `json:"data"`
		Errors []json.RawMessage `json:"errors"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil {
		return "", errors.New("decode response")
	}
	if len(out.Errors) > 0 || out.Data.Organization.SAMLIdentityProvider == nil {
		// The App cannot see SAML identities. That is a server fault, not the user's.
		return "", errors.New("no access to the org's SAML identities")
	}
	for _, n := range out.Data.Organization.SAMLIdentityProvider.ExternalIdentities.Nodes {
		if n.User != nil && strings.EqualFold(n.User.Login, login) && n.SAMLIdentity != nil && n.SAMLIdentity.NameID != "" {
			return n.SAMLIdentity.NameID, nil
		}
	}
	return "", ErrNoSAMLIdentity
}

// IsActiveOrgMember reports whether login is an active member of the org:
// state "active", so a pending invitation is not enough. It uses the App's
// installation token (the App needs Members: read), so copilot-cli's user
// tokens need no permissions. Answers are cached for a minute; errors are
// not cached.
func (g *Client) IsActiveOrgMember(ctx context.Context, login string) (bool, error) {
	key := strings.ToLower(login)
	if g.memberCache != nil {
		if v, ok := g.memberCache.Get(key); ok {
			return v.(bool), nil
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		"https://api.github.com/orgs/"+url.PathEscape(g.org)+"/memberships/"+url.PathEscape(login), nil)
	if err != nil {
		return false, errors.New("building memberships request")
	}
	if err := g.setAuthHeaders(req); err != nil {
		return false, err
	}
	// Never follow a redirect: only a 200 or a 404 is an answer.
	client := *g.httpClient
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		// The *url.Error names the URL, and so the login: keep only its type.
		return false, fmt.Errorf("calling GitHub memberships: %T", err)
	}
	defer resp.Body.Close()
	var active bool
	switch resp.StatusCode {
	case http.StatusOK:
		var m struct {
			State string `json:"state"`
			User  struct {
				Login string `json:"login"`
			} `json:"user"`
		}
		if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&m); err != nil {
			return false, errors.New("decode membership response")
		}
		active = m.State == "active" && strings.EqualFold(m.User.Login, login)
	case http.StatusNotFound:
	default:
		return false, fmt.Errorf("GitHub API returned %d", resp.StatusCode)
	}
	if g.memberCache != nil {
		g.memberCache.Set(key, active)
	}
	return active, nil
}

// SeatListing is one seat from GET /orgs/{org}/copilot/billing/seats.
type SeatListing struct {
	CreatedAt               time.Time  `json:"created_at"`
	LastActivityAt          *time.Time `json:"last_activity_at"`
	PendingCancellationDate *string    `json:"pending_cancellation_date"`
	Assignee                struct {
		ID    int64  `json:"id"`
		Login string `json:"login"`
	} `json:"assignee"`
	// Non-nil when the seat comes from a team; selected_users cannot remove those.
	AssigningTeam *struct {
		Slug string `json:"slug"`
	} `json:"assigning_team"`
}

// ListCopilotSeats returns every seat in the org. It fails unless the pages
// add up to total_seats, so a caller never acts on a partial list.
func (g *Client) ListCopilotSeats(ctx context.Context) ([]SeatListing, error) {
	var seats []SeatListing
	for page := 1; ; page++ {
		u := fmt.Sprintf("https://api.github.com/orgs/%s/copilot/billing/seats?per_page=100&page=%d", g.org, page)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return nil, fmt.Errorf("create request: %w", err)
		}
		if err := g.setAuthHeaders(req); err != nil {
			return nil, err
		}
		resp, err := g.httpClient.Do(req)
		if err != nil {
			return nil, fmt.Errorf("execute request: %w", err)
		}
		var body struct {
			TotalSeats int           `json:"total_seats"`
			Seats      []SeatListing `json:"seats"`
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			return nil, fmt.Errorf("GitHub API returned %d", resp.StatusCode)
		}
		err = json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&body)
		resp.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("decode response: %w", err)
		}
		seats = append(seats, body.Seats...)
		if len(body.Seats) == 0 || len(seats) >= body.TotalSeats {
			if len(seats) != body.TotalSeats {
				return nil, fmt.Errorf("listed %d seats, GitHub reports %d", len(seats), body.TotalSeats)
			}
			return seats, nil
		}
	}
}

// Repository is the part of GET /repos/{owner}/{repo} the Fleet repo lookup needs.
type Repository struct {
	ID            int64  `json:"id"`
	OwnerID       int64  `json:"owner_id"`
	FullName      string `json:"full_name"`
	Private       bool   `json:"private"`
	DefaultBranch string `json:"default_branch"`
}

// ErrRepoNotFound means GitHub did not show the repository to the App: it does
// not exist, was renamed, or the App cannot see it. GitHub does not tell these apart.
var ErrRepoNotFound = errors.New("repository not found")

type repoNotFound struct{}

const (
	repoTTL         = 5 * time.Minute
	repoNotFoundTTL = time.Minute
)

// GetRepository looks up one repository with the App's installation token.
// Found and not found are cached (5 and 1 minute); other errors are not.
func (g *Client) GetRepository(ctx context.Context, owner, name string) (*Repository, error) {
	return g.repository(ctx, strings.ToLower(owner+"/"+name), "/repos/"+url.PathEscape(owner)+"/"+url.PathEscape(name), owner)
}

// GetRepositoryByID looks up a repository by its GitHub id, with the same
// cache and 404 policy as GetRepository. A repo outside owner is not found.
func (g *Client) GetRepositoryByID(ctx context.Context, owner string, id int64) (*Repository, error) {
	// ':' cannot occur in an owner or repo name, so this never meets a name key.
	key := "id:" + strings.ToLower(owner) + "/" + strconv.FormatInt(id, 10)
	r, err := g.repository(ctx, key, "/repositories/"+strconv.FormatInt(id, 10), owner)
	if errors.Is(err, errOwnerMismatch) {
		// Cached like a 404, so a repo outside owner costs and looks the same as an unknown id.
		if g.repoCache != nil {
			g.repoCache.SetWithTTL(key, repoNotFound{}, repoNotFoundTTL)
		}
		return nil, ErrRepoNotFound
	}
	return r, err
}

var errOwnerMismatch = errors.New("unexpected repository response")

func (g *Client) repository(ctx context.Context, key, path, owner string) (*Repository, error) {
	if g.repoCache != nil {
		if v, ok := g.repoCache.Get(key); ok {
			if r, ok := v.(*Repository); ok {
				return r, nil
			}
			return nil, ErrRepoNotFound
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		"https://api.github.com"+path, nil)
	if err != nil {
		return nil, errors.New("building repository request")
	}
	if err := g.setAuthHeaders(req); err != nil {
		return nil, err
	}
	// A renamed repo answers 301; only the name asked for counts.
	client := *g.httpClient
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("calling GitHub repos: %T", err) // *url.Error names the repo
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusOK:
	case resp.StatusCode == http.StatusNotFound, resp.StatusCode >= 300 && resp.StatusCode < 400:
		if g.repoCache != nil {
			g.repoCache.SetWithTTL(key, repoNotFound{}, repoNotFoundTTL)
		}
		return nil, ErrRepoNotFound
	default:
		return nil, fmt.Errorf("GitHub API returned %d", resp.StatusCode)
	}
	var d struct {
		ID            int64  `json:"id"`
		FullName      string `json:"full_name"`
		Private       bool   `json:"private"`
		DefaultBranch string `json:"default_branch"`
		Owner         struct {
			ID    int64  `json:"id"`
			Login string `json:"login"`
		} `json:"owner"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&d); err != nil {
		return nil, errors.New("decode repository response")
	}
	if d.ID <= 0 || d.Owner.ID <= 0 || d.FullName == "" || d.DefaultBranch == "" {
		return nil, errors.New("unexpected repository response")
	}
	if !strings.EqualFold(d.Owner.Login, owner) {
		return nil, errOwnerMismatch
	}
	r := &Repository{ID: d.ID, OwnerID: d.Owner.ID, FullName: d.FullName, Private: d.Private, DefaultBranch: d.DefaultBranch}
	if g.repoCache != nil {
		g.repoCache.Set(key, r)
	}
	return r, nil
}
