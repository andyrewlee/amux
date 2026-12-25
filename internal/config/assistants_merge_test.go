package config

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// loadConfigWithFile loads the real config path under a private HOME seeded
// with content, so the test covers the load-then-save baseline end to end.
func loadConfigWithFile(t *testing.T, content string) (*Config, string) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	paths, err := DefaultPaths()
	if err != nil {
		t.Fatalf("DefaultPaths() error = %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(paths.ConfigPath), 0o700); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	writeConfig(t, paths.ConfigPath, content)
	cfg, err := DefaultConfig()
	if err != nil {
		t.Fatalf("DefaultConfig() error = %v", err)
	}
	return cfg, paths.ConfigPath
}

func writeConfig(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
}

func setCommand(cfg *Config, name, command string) {
	assistant := cfg.Assistants[name]
	assistant.Command = command
	cfg.Assistants[name] = assistant
}

func TestSaveAssistantsMergesOntoFile(t *testing.T) {
	tests := []struct {
		name   string
		loaded string // file when this process started
		edited string // file at save time; empty = unchanged since load
		edit   func(*Config)
		want   map[string]any // expected section
	}{
		{
			name:   "entry added by hand after load survives",
			loaded: `{}`,
			edited: `{"assistants": {"handmade": {"command": "handmade --go"}}}`,
			edit:   func(c *Config) { setCommand(c, "claude", "claude --resume") },
			want: map[string]any{
				"handmade": map[string]any{"command": "handmade --go"},
				"claude":   map[string]any{"command": "claude --resume"},
			},
		},
		{
			name:   "unknown keys survive on edited and unedited entries",
			loaded: `{"assistants": {"claude": {"command": "c1", "note": "mine"}, "mytool": {"command": "m", "x": 1}}}`,
			edit:   func(c *Config) { setCommand(c, "claude", "c2") },
			want: map[string]any{
				"claude": map[string]any{"command": "c2", "note": "mine"},
				"mytool": map[string]any{"command": "m", "x": float64(1)},
			},
		},
		{
			name:   "field changed by hand after load survives an edit to another field",
			loaded: `{"assistants": {"claude": {"command": "c1"}}}`,
			edited: `{"assistants": {"claude": {"command": "c1", "interrupt_count": 5}}}`,
			edit:   func(c *Config) { setCommand(c, "claude", "c2") },
			want: map[string]any{
				"claude": map[string]any{"command": "c2", "interrupt_count": float64(5)},
			},
		},
		{
			name:   "removed assistant is removed from the file",
			loaded: `{"assistants": {"MyTool": {"command": "m"}, "other": {"command": "o"}}}`,
			edit:   func(c *Config) { delete(c.Assistants, "mytool") },
			want: map[string]any{
				"other": map[string]any{"command": "o"},
			},
		},
		{
			name:   "entry reset to the built-in is dropped",
			loaded: `{"assistants": {"claude": {"command": "c1"}}}`,
			edit:   func(c *Config) { setCommand(c, "claude", defaultAssistants()["claude"].Command) },
			want:   map[string]any{},
		},
		{
			name:   "reset entry with unknown keys keeps only those",
			loaded: `{"assistants": {"claude": {"command": "c1", "note": "mine"}}}`,
			edit:   func(c *Config) { setCommand(c, "claude", defaultAssistants()["claude"].Command) },
			want: map[string]any{
				"claude": map[string]any{"note": "mine"},
			},
		},
		{
			name:   "other spellings of an edited name collapse into it",
			loaded: `{"assistants": {"Claude": {"command": "c1", "note": "mine"}}}`,
			edit:   func(c *Config) { setCommand(c, "claude", "c2") },
			want: map[string]any{
				"claude": map[string]any{"command": "c2", "note": "mine"},
			},
		},
		{
			name:   "edited custom entry missing from the file is written whole",
			loaded: `{"assistants": {"mytool": {"command": "m", "interrupt_count": 3, "interrupt_delay_ms": 50}}}`,
			edited: `{}`,
			edit:   func(c *Config) { setCommand(c, "mytool", "m2") },
			want: map[string]any{
				"mytool": map[string]any{"command": "m2", "interrupt_count": float64(3), "interrupt_delay_ms": float64(50)},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, path := loadConfigWithFile(t, tt.loaded)
			if tt.edited != "" {
				writeConfig(t, path, tt.edited)
			}
			tt.edit(cfg)
			if err := cfg.SaveAssistants(); err != nil {
				t.Fatalf("SaveAssistants() error = %v", err)
			}
			if got := readAssistantsSection(t, path); !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("assistants = %#v\nwant %#v", got, tt.want)
			}
		})
	}
}

// TestSaveAssistantsAdvancesBaseline: the second save must diff against the
// first, not against the load. Otherwise it re-applies the first edit over
// whatever the file says by then.
func TestSaveAssistantsAdvancesBaseline(t *testing.T) {
	cfg, path := loadConfigWithFile(t, `{}`)
	setCommand(cfg, "claude", "claude --one")
	if err := cfg.SaveAssistants(); err != nil {
		t.Fatalf("first SaveAssistants() error = %v", err)
	}

	writeConfig(t, path, `{"assistants": {"claude": {"command": "claude --by-hand"}, "handmade": {"command": "h"}}}`)
	setCommand(cfg, "codex", "codex --two")
	if err := cfg.SaveAssistants(); err != nil {
		t.Fatalf("second SaveAssistants() error = %v", err)
	}

	want := map[string]any{
		"claude":   map[string]any{"command": "claude --by-hand"},
		"handmade": map[string]any{"command": "h"},
		"codex":    map[string]any{"command": "codex --two"},
	}
	if got := readAssistantsSection(t, path); !reflect.DeepEqual(got, want) {
		t.Fatalf("assistants = %#v\nwant %#v", got, want)
	}
}

// TestSaveAssistantsFailureKeepsEditPending: a failed save must not advance
// the baseline, or the retry would find nothing to write.
func TestSaveAssistantsFailureKeepsEditPending(t *testing.T) {
	cfg, path := loadConfigWithFile(t, `{}`)
	setCommand(cfg, "claude", "claude --one")
	writeConfig(t, path, `not json`)
	if err := cfg.SaveAssistants(); err == nil {
		t.Fatal("SaveAssistants() error = nil over malformed config, want refusal")
	}
	writeConfig(t, path, `{}`)
	if err := cfg.SaveAssistants(); err != nil {
		t.Fatalf("retry SaveAssistants() error = %v", err)
	}
	want := map[string]any{"claude": map[string]any{"command": "claude --one"}}
	if got := readAssistantsSection(t, path); !reflect.DeepEqual(got, want) {
		t.Fatalf("assistants = %#v, want %#v", got, want)
	}
}
