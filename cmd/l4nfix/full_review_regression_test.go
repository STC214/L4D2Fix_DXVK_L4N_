//go:build windows

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func makeUserDirectory(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0755); err != nil {
		t.Fatal(err)
	}
}

func TestSteamRestorePreservesLaterConfigEdits(t *testing.T) {
	for _, scenario := range []string{"neighboring app", "manual launch options", "new launch field"} {
		t.Run(scenario, func(t *testing.T) {
			root := t.TempDir()
			steam, game, backup := filepath.Join(root, "steam"), filepath.Join(root, "game"), filepath.Join(root, "backup")
			const rel = "userdata/1/config/localconfig.vdf"
			const installed = "-new-l4n"
			gameConfig := "\"LaunchOptions\" \"-old-l4n\""
			if scenario == "new launch field" {
				gameConfig = "\"LastPlayed\" \"42\""
			}
			config := steamConfigFixture("\"apps\" { \"550\" { " + gameConfig + " } \"730\" { \"SomeSetting\" \"before\" } }")
			testFiles(t, steam, map[string][]byte{rel: []byte(config)})
			m := &manifest{GameRoot: game, LaunchOptions: installed}
			if err := setSteamLaunchOptionsForRoots(m, backup, installed, []string{steam}); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(steam, rel)
			b, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			edited := strings.Replace(string(b), "\"before\"", "\"after\"", 1)
			if scenario == "manual launch options" {
				edited = strings.Replace(edited, installed, "-manual", 1)
			}
			testFiles(t, steam, map[string][]byte{rel: []byte(edited)})
			if err := restoreFromBackup(backup); err != nil {
				t.Fatal(err)
			}
			b, err = os.ReadFile(path)
			if err != nil || !strings.Contains(string(b), "\"SomeSetting\" \"after\"") {
				t.Fatalf("unrelated Steam preferences were overwritten: %q %v", b, err)
			}
			switch scenario {
			case "manual launch options":
				if string(b) != edited {
					t.Fatal("user's new launch options changed")
				}
			case "new launch field":
				if strings.Contains(string(b), "\"LaunchOptions\"") || !strings.Contains(string(b), "\"LastPlayed\" \"42\"") {
					t.Fatal("only the inserted field should be removed")
				}
			default:
				if !strings.Contains(string(b), "\"LaunchOptions\" \"-old-l4n\"") {
					t.Fatal("original launch options not restored")
				}
			}
		})
	}
}

func TestRestorePreflightsUserDirectoryAtFormerFile(t *testing.T) {
	root := t.TempDir()
	game, backup := filepath.Join(root, "game"), filepath.Join(root, "backup")
	testFiles(t, game, map[string][]byte{"existing.txt": []byte("installed")})
	testFiles(t, backup, map[string][]byte{"files/existing.txt": []byte("original")})
	makeUserDirectory(t, filepath.Join(game, "new.txt"))
	original := filepath.Join(backup, "files/existing.txt")
	h, err := fileHash(original)
	if err != nil {
		t.Fatal(err)
	}
	m := &manifest{GameRoot: game, Files: []fileEntry{
		{Target: filepath.Join(game, "existing.txt"), Rel: "existing.txt", Existed: true, Backup: original, BackupSHA256: h},
		{Target: filepath.Join(game, "new.txt"), Rel: "new.txt"},
	}}
	if err := saveManifest(m, backup); err != nil {
		t.Fatal(err)
	}
	if err := restoreFromBackup(backup); err == nil {
		t.Fatal("restore accepted a user directory at the former file path")
	}
	b, err := os.ReadFile(filepath.Join(game, "existing.txt"))
	if err != nil || string(b) != "installed" {
		t.Fatalf("restore changed an earlier file: %q %v", b, err)
	}
	if st, err := os.Stat(filepath.Join(game, "new.txt")); err != nil || !st.IsDir() {
		t.Fatal("user directory was removed", err)
	}
	if !exists(filepath.Join(backup, "manifest.json")) {
		t.Fatal("rollback journal was lost")
	}
}

func TestMODRestorePreflightsAllDestinationTypes(t *testing.T) {
	for _, rel := range []string{"left4dead2/addons/b.vpk", videoSettingsRelativePath} {
		t.Run(rel, func(t *testing.T) {
			root := t.TempDir()
			game, res := filepath.Join(root, "game"), filepath.Join(root, "resources")
			const first = "left4dead2/addons/a.vpk"
			testFiles(t, game, map[string][]byte{first: []byte("saved"), "left4dead2/addons/b.vpk": []byte("b"), videoSettingsRelativePath: []byte("video")})
			if err := backupModsAt(game, res); err != nil {
				t.Fatal(err)
			}
			testFiles(t, game, map[string][]byte{first: []byte("later edit")})
			collision := filepath.Join(game, filepath.FromSlash(rel))
			if err := os.Remove(collision); err != nil {
				t.Fatal(err)
			}
			makeUserDirectory(t, collision)
			if err := restoreModsAt(game, res); err == nil {
				t.Fatal("restore accepted directory in place of a file")
			}
			b, err := os.ReadFile(filepath.Join(game, first))
			if err != nil || string(b) != "later edit" {
				t.Fatalf("destination conflict caused partial restore: %q %v", b, err)
			}
		})
	}
}

func TestMODBackupFailureKeepsMatchingPreviousSnapshot(t *testing.T) {
	root := t.TempDir()
	game, res := filepath.Join(root, "game"), filepath.Join(root, "resources")
	const mod = "left4dead2/addons/example.vpk"
	testFiles(t, game, map[string][]byte{mod: []byte("old-mod"), videoSettingsRelativePath: []byte("old-video")})
	if err := backupModsAt(game, res); err != nil {
		t.Fatal(err)
	}
	testFiles(t, game, map[string][]byte{mod: []byte("new-mod")})
	video := videoSettingsPath(game)
	if err := os.Remove(video); err != nil {
		t.Fatal(err)
	}
	makeUserDirectory(t, video)
	if err := backupModsAt(game, res); err == nil {
		t.Fatal("unreadable display settings accepted")
	}
	if err := os.Remove(video); err != nil {
		t.Fatal(err)
	}
	testFiles(t, game, map[string][]byte{videoSettingsRelativePath: []byte("new-video")})
	if err := restoreModsAt(game, res); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{mod: "old-mod", videoSettingsRelativePath: "old-video"} {
		got, err := os.ReadFile(filepath.Join(game, filepath.FromSlash(path)))
		if err != nil || string(got) != want {
			t.Fatalf("mismatched backup generation at %s: %q %v", path, got, err)
		}
	}
}
