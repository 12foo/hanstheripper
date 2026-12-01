package config

import "sync"

// Store holds the configuration that the running server is using. It is the
// one place that changes when a configuration is applied at runtime, so the
// API and the pipeline cannot disagree about which values are in force.
type Store struct {
	mu  sync.RWMutex
	cfg Config
}

// NewStore returns a Store with cfg as its initial value.
func NewStore(cfg Config) *Store {
	return &Store{cfg: cfg}
}

// Current returns a snapshot of the configuration in force.
func (s *Store) Current() Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg
}

// Set replaces the configuration in force. Callers are responsible for
// validating the configuration and for applying the changes that depend on
// it before making it visible.
func (s *Store) Set(cfg Config) {
	s.mu.Lock()
	s.cfg = cfg
	s.mu.Unlock()
}
