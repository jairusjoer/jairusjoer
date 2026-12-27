// Package config loads, validates and saves the configuration file.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jairusjoer/jairusjoer/apps/jjjunior/protocol"
)

// Store is the configuration file and its current content.
type Store struct {
	path      string
	providers []string
	harnesses []string

	mu      sync.Mutex
	current protocol.Config
}

// Defaults is the configuration before the user sets anything.
func Defaults() protocol.Config {
	return protocol.Config{TriggerLabel: "jjjunior", MaxRounds: 3, Parallel: 2, Timeout: "60m"}
}

// Load reads the file at path. A missing file is an empty configuration.
func Load(path string, providers, harnesses []string) (*Store, error) {
	s := &Store{path: path, providers: providers, harnesses: harnesses, current: Defaults()}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}
	c := Defaults()
	if err := json.Unmarshal(data, &c); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	c = normalise(c)
	if err := s.validate(c); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	s.current = c
	return s, nil
}

// normalise drops what is easy to type by accident.
func normalise(c protocol.Config) protocol.Config {
	c.Assignee, c.TriggerLabel = strings.TrimSpace(c.Assignee), strings.TrimSpace(c.TriggerLabel)
	c.Scope = strings.Trim(strings.TrimSpace(c.Scope), "/")
	return c
}

// Get returns the current configuration.
func (s *Store) Get() protocol.Config {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.current
}

// Save validates c and replaces the file atomically.
func (s *Store) Save(c protocol.Config) error {
	c = normalise(c)
	if err := s.validate(c); err != nil {
		return &Invalid{err}
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return fmt.Errorf("save config: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(s.path), "config-*.json")
	if err != nil {
		return fmt.Errorf("save config: %w", err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }() // gone already after the rename
	_, err = tmp.Write(append(data, '\n'))
	if err := errors.Join(err, tmp.Close()); err != nil {
		return fmt.Errorf("save config: %w", err)
	}
	if err := os.Rename(tmp.Name(), s.path); err != nil {
		return fmt.Errorf("save config: %w", err)
	}
	s.current = c
	return nil
}

// Invalid is a configuration the user has to correct.
type Invalid struct{ error }

func (s *Store) validate(c protocol.Config) error {
	if c.TriggerLabel == "" || strings.ContainsAny(c.TriggerLabel, `,"`) {
		return errors.New("triggerLabel must be one label")
	}
	if c.MaxRounds < 1 || c.Parallel < 1 {
		return errors.New("maxRounds and parallel must be at least 1")
	}
	if d, err := time.ParseDuration(c.Timeout); err != nil || d <= 0 {
		return errors.New(`timeout must be a positive duration such as "60m"`)
	}
	if c.Provider != "" && !slices.Contains(s.providers, c.Provider) {
		return fmt.Errorf("provider must be one of %s", strings.Join(s.providers, ", "))
	}
	if c.Harness != "" && !slices.Contains(s.harnesses, c.Harness) {
		return fmt.Errorf("harness must be one of %s", strings.Join(s.harnesses, ", "))
	}
	if strings.ContainsAny(c.Scope, " ?#&") || slices.Contains(strings.Split(c.Scope, "/"), "..") {
		return errors.New("scope must be a group, owner or repository path")
	}
	return nil
}

// Missing lists the keys that have to be set before anything can run.
func Missing(c protocol.Config) []string {
	missing := []string{}
	for _, key := range []struct{ name, value string }{
		{"provider", c.Provider}, {"scope", c.Scope}, {"harness", c.Harness},
	} {
		if key.value == "" {
			missing = append(missing, key.name)
		}
	}
	return missing
}
