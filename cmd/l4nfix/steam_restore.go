//go:build windows

package main

import (
	"fmt"
	"os"
)

type steamRestoreEdit struct {
	path, original, updated string
	missing                 bool
}

func planSteamRestore(m *manifest) ([]steamRestoreEdit, error) {
	var edits []steamRestoreEdit
	for _, e := range m.SteamConfigs {
		old, err := os.ReadFile(e.Backup)
		if err != nil {
			return nil, err
		}
		current, err := os.ReadFile(e.Target)
		missing := os.IsNotExist(err)
		if err != nil && !missing {
			return nil, err
		}
		after := string(old)
		if e.AppliedOptions != nil || m.LaunchOptions != "" {
			if missing {
				continue // Respect a config the user moved or removed later.
			}
			if string(current) == after {
				continue // The Steam write did not commit, or is already restored.
			}
			installed := m.LaunchOptions
			if e.AppliedOptions != nil {
				installed = *e.AppliedOptions
			}
			after, err = restoreSteamLaunchText(string(old), string(current), installed)
			if err != nil {
				return nil, fmt.Errorf("Steam 配置保留，已停止还原: %s: %w", e.Target, err)
			}
		}
		if missing || string(current) != after {
			edits = append(edits, steamRestoreEdit{e.Target, string(current), after, missing})
		}
	}
	return edits, nil
}

func (e steamRestoreEdit) apply() error {
	b, err := os.ReadFile(e.path)
	if (e.missing && !os.IsNotExist(err)) || (!e.missing && (err != nil || string(b) != e.original)) {
		return fmt.Errorf("Steam 配置在还原期间发生变化: %s", e.path)
	}
	return writeFileAtomic(e.path, []byte(e.updated), 0644)
}
