//go:build windows

package main

import (
	"os"
	"path/filepath"
	"testing"
)

// Opt-in: inspect local copies without running upstream executables or touching
// Steam or the game directory. Filenames identify the reviewed snapshot.
func TestUpstreamDecemberLayouts(t *testing.T) {
	dir := os.Getenv("L4N_DECEMBER_FIXTURES")
	if dir == "" {
		t.Skip("set L4N_DECEMBER_FIXTURES to audit the December archives")
	}
	for _, tc := range []struct {
		kind, archive, version string
		want, skip             []string
	}{
		{"dxvk", "upstream-dxvk-20261226.tar.gz", "", []string{"x32/dxgi.dll", "x32/dxvk_d3d9.dll", "x32/bin/dxvk_d3d9.dll"}, nil},
		{"l4n", "upstream-l4n-20261226.7z", "2.58.0", []string{"bin/left4neko.dll", "left4dead2/neko/config.vdf"}, nil},
		{"evolved", "upstream-evo-20261226.zip", "1.3.3", []string{"bin/neko/plugins/evo/EvoShader.dll", "bin/neko/plugins/L4D2Evolved.dll"}, []string{"bin/winmm.dll", "Evolved/d3d9.dll", "bin/neko/plugins/L4D2JiggleTuner.dll.a"}},
		{"skeeto", "upstream-skeeto-20261226.zip", "2.3.4", []string{"bin/wininet.dll", "skeeto.dll"}, []string{"Skeeto Setup.exe"}},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			p, err := preparePackage(filepath.Join(dir, tc.archive), t.TempDir(), tc.kind)
			if err != nil {
				t.Fatal(err)
			}
			if tc.version != "" {
				got := packageVersion(tc.kind, p.NormalizedDir)
				if tc.kind == "l4n" {
					got = preparedL4NVersion(p)
				}
				if got != tc.version {
					t.Fatalf("version = %q, want %q", got, tc.version)
				}
			}
			for _, rel := range tc.want {
				if !exists(filepath.Join(p.NormalizedDir, rel)) {
					t.Error("missing " + rel)
				}
			}
			for _, rel := range tc.skip {
				if exists(filepath.Join(p.NormalizedDir, rel)) {
					t.Error("unexpected " + rel)
				}
			}
			t.Logf("version %s, %d normalized files, archive SHA256 %s", tc.version, len(p.Files), p.SHA256)
		})
	}
	t.Run("skeeto-preset", func(t *testing.T) {
		if err := validateSkeetoModFile("3782512354", filepath.Join(dir, "upstream-skeeto-preset-20261226.vpk"), 299164485); err != nil {
			t.Fatal(err)
		}
	})
}
