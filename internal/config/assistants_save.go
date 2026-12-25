package config

import (
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/andyrewlee/amux/internal/fsatomic"
)

// SaveAssistants persists this process's assistant edits to the "assistants"
// config-file section, so a Settings-dialog edit to an assistant's command
// survives a restart. Only what changed since the last load or save is
// written; entries and fields someone else put in the file meanwhile stay.
// A failed save keeps the old baseline, so a retry still sees the edits.
func (c *Config) SaveAssistants() error {
	if c == nil || c.Paths == nil {
		return nil
	}
	if err := saveAssistants(c.Paths.ConfigPath, c.assistantsBaseline, c.Assistants); err != nil {
		return err
	}
	c.assistantsBaseline = maps.Clone(c.Assistants)
	return nil
}

func saveAssistants(path string, baseline, assistants map[string]AssistantConfig) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}

	// Same contract as saveUISettings: an unreadable or non-object existing
	// file is refused outright so a save cannot drop sections it does not own
	// (e.g. "ui"). The sibling flock keeps the read→mutate→write atomic
	// against another process's save so disjoint section edits cannot be
	// lost.
	lockFile, err := fsatomic.LockFile(path+".lock", false)
	if err != nil {
		return err
	}
	defer fsatomic.UnlockFile(lockFile)
	payload, err := readConfigForUpdate(path, readConfigPath)
	if err != nil {
		return err
	}

	section, ok := payload["assistants"].(map[string]any)
	if !ok || section == nil {
		section = map[string]any{}
	}
	mergeAssistants(section, baseline, assistants)
	payload["assistants"] = section

	// Crash-safe write (temp + fsync + atomic rename), matching saveUISettings.
	return fsatomic.WriteJSON(path, payload)
}

// mergeAssistants applies the difference between baseline and assistants to
// the section as it is on disk now. An assistant that did not change is not
// touched at all — not even normalized — and one present in baseline but gone
// from assistants was removed here, so its entry goes too.
func mergeAssistants(section map[string]any, baseline, assistants map[string]AssistantConfig) {
	for name := range baseline {
		if _, kept := assistants[name]; !kept {
			takeAssistantEntry(section, name)
		}
	}
	builtins := defaultAssistants()
	for name, cfg := range assistants {
		base, known := baseline[name]
		if known && base == cfg {
			continue
		}
		entry, onDisk := takeAssistantEntry(section, name)
		// With no entry to merge into there is nothing to preserve, so the
		// whole assistant is written, not just the edited field: a custom
		// entry holding only part of its settings would load differently
		// from what the user just confirmed.
		all := !known || !onDisk
		builtin, isBuiltin := builtins[normalizeAssistantName(name)]
		if all || cfg.Command != base.Command {
			setUnlessInherited(entry, "command", cfg.Command, isBuiltin && cfg.Command == builtin.Command)
		}
		if all || cfg.InterruptDelayMs != base.InterruptDelayMs {
			setUnlessInherited(entry, "interrupt_delay_ms", cfg.InterruptDelayMs,
				isBuiltin && cfg.InterruptDelayMs == builtin.InterruptDelayMs)
		}
		if all || cfg.InterruptCount != base.InterruptCount {
			// A zero count is never written: the loader coerces a
			// present-but-zero count to 1, so it could not round-trip.
			setUnlessInherited(entry, "interrupt_count", cfg.InterruptCount,
				cfg.InterruptCount <= 0 || isBuiltin && cfg.InterruptCount == builtin.InterruptCount)
		}
		if len(entry) > 0 { // an entry with nothing to say is dropped: absent means inherit
			section[normalizeAssistantName(name)] = entry
		}
	}
}

// setUnlessInherited writes one entry field, or removes it when the value is
// what the loader would resolve anyway. Writing resolved defaults would pin
// today's values and shut a future built-in revision out of every saved
// config. An explicit zero delay still lands (0 != built-in 200) — the
// present-vs-absent distinction the loader relies on.
func setUnlessInherited(entry map[string]any, key string, value any, inherited bool) {
	if inherited {
		delete(entry, key)
		return
	}
	entry[key] = value
}

// takeAssistantEntry removes name's entry from the section and returns a copy
// to edit, never nil. The loader matches names case-insensitively, so every
// spelling is taken: leaving a hand-written "Claude" beside the "claude" being
// saved would let either one win the next load. found is false when there was
// no usable entry.
func takeAssistantEntry(section map[string]any, name string) (entry map[string]any, found bool) {
	entry = map[string]any{}
	normalized := normalizeAssistantName(name)
	for _, key := range slices.Sorted(maps.Keys(section)) {
		if normalizeAssistantName(key) != normalized {
			continue
		}
		if fields, ok := section[key].(map[string]any); ok {
			maps.Copy(entry, fields)
			found = true
		}
		delete(section, key)
	}
	return entry, found
}
