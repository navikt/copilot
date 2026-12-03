package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/navikt/copilot/mcp-registry/internal/registry"
)

// Store keeps the last validated fleet-control snapshot.
type Store struct {
	mu       sync.RWMutex
	reloadMu sync.Mutex
	config   *Config
	fleet    *FleetControlRegistry
	servers  []registry.ServerResponse
	loaded   bool
}

// NewStore starts empty until the first successful reload.
func NewStore(config *Config, fleet *FleetControlRegistry) *Store {
	return &Store{config: config, fleet: fleet}
}

func (s *Store) parseSnapshot(data []byte, updatedAt time.Time) ([]registry.ServerResponse, error) {
	raw, err := registry.DecodeStaticRegistry(data)
	if err != nil {
		return nil, fmt.Errorf("parsing registry snapshot JSON: %w", err)
	}
	if err = registry.ValidateRegistry(&raw); err != nil {
		return nil, fmt.Errorf("validating registry snapshot: %w", err)
	}

	if s.config != nil {
		data = substituteVariables(data, s.config)
	}

	staticData, err := registry.DecodeStaticRegistry(data)
	if err != nil {
		return nil, fmt.Errorf("parsing registry snapshot JSON: %w", err)
	}
	if s.config != nil {
		if err = registry.ValidateSubstitutedRegistry(&raw, &staticData); err != nil {
			return nil, fmt.Errorf("validating registry snapshot after substitution: %w", err)
		}
	}

	servers := make([]registry.ServerResponse, 0, len(staticData.Servers))

	for _, server := range staticData.Servers {
		servers = append(servers, serverToResponse(server, updatedAt))
	}

	return servers, nil
}

func serverToResponse(s registry.StaticServerData, defaultUpdatedAt time.Time) registry.ServerResponse {
	publishedAt := defaultUpdatedAt
	if s.PublishedAt != "" {
		if parsed, err := time.Parse(time.RFC3339, s.PublishedAt); err == nil {
			publishedAt = parsed
		}
	}
	status := s.Status
	if status == "" {
		status = registry.StatusActive
	}
	return registry.ServerResponse{
		Server: registry.ServerJSON{
			Schema:      registry.CurrentSchemaURL,
			Name:        s.Name,
			Title:       s.Title,
			Description: s.Description,
			Version:     s.Version,
			WebsiteURL:  s.WebsiteURL,
			Repository:  s.Repository,
			Remotes:     s.Remotes,
			Packages:    s.Packages,
			Meta:        s.Meta,
		},
		Meta: registry.ResponseMeta{
			Official: &registry.Extensions{
				Status:      status,
				PublishedAt: publishedAt,
				UpdatedAt:   defaultUpdatedAt,
				IsLatest:    true,
			},
			NavRegistry: navRegistryMeta(s),
		},
	}
}

// Reload applies the snapshot only after a successful fetch and validation.
func (s *Store) Reload(ctx context.Context) error {
	s.reloadMu.Lock()
	defer s.reloadMu.Unlock()
	servers, err := s.fleet.fetch(ctx, s.parseSnapshot)
	if errors.Is(err, errNotModified) {
		return nil
	}
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.servers = servers
	s.loaded = true
	return nil
}

// Ready reports whether a fleet-control snapshot has been applied.
func (s *Store) Ready() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.loaded
}

// GetServers returns a copy of the current list, or an empty list before the first snapshot.
func (s *Store) GetServers() []registry.ServerResponse {
	s.mu.RLock()
	defer s.mu.RUnlock()
	servers := make([]registry.ServerResponse, len(s.servers))
	copy(servers, s.servers)
	return servers
}

// GetServer returns nil if the snapshot has no matching name and version.
func (s *Store) GetServer(name, version string) *registry.ServerResponse {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, sr := range s.servers {
		if sr.Server.Name == name && (version == "latest" || sr.Server.Version == version) {
			return &sr
		}
	}
	return nil
}

// StartRefresher runs a background loop refreshing entries at the given interval.
func (s *Store) StartRefresher(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	go func() {
		defer ticker.Stop()
		s.runRefresher(ctx, ticker.C)
	}()
}

func (s *Store) runRefresher(ctx context.Context, ticks <-chan time.Time) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticks:
			if err := s.Reload(ctx); err != nil {
				slog.Warn("Fleet-control snapshot fetch failed, keeping last good set", "error", err)
			}
		}
	}
}
