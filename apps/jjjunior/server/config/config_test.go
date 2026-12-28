package config

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/jairusjoer/jairusjoer/apps/jjjunior/protocol"
)

func load(path string) (*Store, error) {
	return Load(path, []string{"gitlab"}, []string{"claude"})
}

func TestStore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "config.json")
	s, err := load(path)
	if err != nil || s.Get() != Defaults() || len(Missing(s.Get())) != 3 {
		t.Fatalf("%+v %v", s, err)
	}

	c := s.Get()
	c.Provider, c.Harness, c.Scope = "gitlab", "claude", " /a/b/ "
	if err := s.Save(c); err != nil {
		t.Fatal(err)
	}
	again, err := load(path)
	if err != nil || again.Get().Scope != "a/b" || len(Missing(again.Get())) != 0 {
		t.Fatalf("%+v %v", again.Get(), err)
	}
	if info, _ := os.Stat(path); runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatal(info.Mode())
	}

	for name, change := range map[string]func(*protocol.Config){
		"label":    func(c *protocol.Config) { c.TriggerLabel = "a,b" },
		"rounds":   func(c *protocol.Config) { c.MaxRounds = 0 },
		"parallel": func(c *protocol.Config) { c.Parallel = 0 },
		"timeout":  func(c *protocol.Config) { c.Timeout = "-1m" },
		"provider": func(c *protocol.Config) { c.Provider = "svn" },
		"harness":  func(c *protocol.Config) { c.Harness = "vim" },
		"scope":    func(c *protocol.Config) { c.Scope = "a/../b" },
	} {
		bad := again.Get()
		change(&bad)
		if err := again.Save(bad); err == nil {
			t.Error(name, "accepted")
		}
	}
}

func TestBadFiles(t *testing.T) {
	dir := t.TempDir()
	for name, content := range map[string]string{"syntax": "{", "value": `{"maxRounds":0}`} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := load(path); err == nil {
			t.Error(name, "loaded")
		}
	}
	if _, err := load(dir); err == nil {
		t.Error("loaded a directory")
	}
}

func TestLoadNormalises(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	content := `{"scope":" my-group/ ","assignee":" me ","triggerLabel":" jj "}`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := load(path)
	if err != nil {
		t.Fatal(err)
	}
	if c := s.Get(); c.Scope != "my-group" || c.Assignee != "me" || c.TriggerLabel != "jj" {
		t.Fatalf("%+v", c)
	}
}

func TestSaveFails(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{filepath.Join(file, "config.json"), dir} {
		s := &Store{path: path}
		if err := s.Save(Defaults()); err == nil {
			t.Error("saved to", path)
		}
	}
}
