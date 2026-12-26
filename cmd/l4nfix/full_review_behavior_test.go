//go:build windows

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func userScenario(t *testing.T) {
	t.Helper()
	if os.Getenv("L4N_USER_SCENARIOS") != "1" {
		t.Skip("independent user scenario run")
	}
}

type endedDownload struct{}

func (endedDownload) Read([]byte) (int, error) { return 0, context.DeadlineExceeded }

func TestUserScenarioOfflineThenInterruptedHistoryRetry(t *testing.T) {
	userScenario(t)
	res := t.TempDir()
	bodies := map[string][]byte{}
	var rows []catalogResource
	for _, version := range []string{"2.49.0", "2.50.0", "2.51.0"} {
		body := l4nPayload(t, version)
		release := l4nReleaseFixture(version, body).Assets[0]
		row := catalogResource{"l4n", version, "l4n/" + release.Name, release.URL, release.Size, release.Digest[len("sha256:"):]}
		rows = append(rows, row)
		bodies[row.URL] = body
	}
	testFiles(t, res, map[string][]byte{rows[0].Archive: bodies[rows[0].URL]})
	failing := true
	var requests []string
	client := &http.Client{Transport: workshopTransport(func(r *http.Request) (*http.Response, error) {
		url := r.URL.String()
		requests = append(requests, url)
		var body io.Reader = bytes.NewReader(bodies[url])
		if failing && url == rows[2].URL {
			body = io.MultiReader(bytes.NewReader(bodies[url][:4]), endedDownload{})
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(body), Header: make(http.Header)}, nil
	})}
	if err := downloadEmbeddedHistory(context.Background(), client, res, rows); err == nil {
		t.Fatal("partial history update reported success")
	}
	if len(discoverVersionOptions(res, "l4n", "l4n")) != 2 {
		t.Fatal("after interruption only the cached version and successful download should be selectable")
	}
	failing = false
	if err := downloadEmbeddedHistory(context.Background(), client, res, rows); err != nil {
		t.Fatal(err)
	}
	if want := []string{rows[1].URL, rows[2].URL, rows[2].URL}; !reflect.DeepEqual(requests, want) {
		t.Fatalf("requests: %v; want %v", requests, want)
	}
	if len(discoverVersionOptions(res, "l4n", "l4n")) != 3 {
		t.Fatal("retry did not make all versions available")
	}
}

func TestUserScenarioOfflineBundleDeployAndCleanEvo(t *testing.T) {
	userScenario(t)
	source := os.Getenv("L4N_OFFLINE_RESOURCE_ROOT")
	if source == "" {
		t.Fatal("an extracted candidate ZIP is required")
	}
	r, path, err := selectDeployablePlatformResource(source, "evolved", "")
	if err != nil {
		t.Fatal(err)
	}
	root, res, game := platformTestEnvironment(t)
	archive := filepath.Join(res, r.Archive)
	if err := copyFile(path, archive); err != nil {
		t.Fatal(err)
	}
	index, err := json.Marshal(workshopIndex{Resources: []workshopResource{r}, Latest: map[string]string{"evolved": r.Archive}})
	if err != nil {
		t.Fatal(err)
	}
	testFiles(t, res, map[string][]byte{"workshop-index.json": index})
	if err := deployPlatform(root, res, game, "evolved", ""); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(game, "Evolved", "config.txt")
	if b, err := os.ReadFile(config); err != nil || !bytes.Contains(b, []byte("NoHmdWorldNavigationEnabled=true")) {
		t.Fatal("Evo configuration not deployed", err)
	}
	if err := restorePlatform(root, game, true); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(config); err != nil || !bytes.Contains(b, []byte("NoHmdWorldNavigationEnabled=false")) {
		t.Fatal("original configuration not restored", err)
	}
	if _, err := ensureBaseDeployed(root, game); err != nil {
		t.Fatal("platform cleanup changed base", err)
	}
}

func TestUserScenarioSteamCleanupRetriesAfterLocalConfigRepair(t *testing.T) {
	userScenario(t)
	root := t.TempDir()
	game, steam, journal := filepath.Join(root, "game"), filepath.Join(root, "steam"), filepath.Join(root, "backup")
	const path = "userdata/1/config/localconfig.vdf"
	testFiles(t, steam, map[string][]byte{path: []byte(steamConfigFixture("\"apps\" { \"550\" { \"LaunchOptions\" \"-original\" } }"))})
	testFiles(t, game, map[string][]byte{"tracked.txt": []byte("original game file")})
	testFiles(t, root, map[string][]byte{"patch.txt": []byte("installed game file")})
	m := &manifest{GameRoot: game}
	tracked := filepath.Join(game, "tracked.txt")
	if err := copyWithBackup(m, journal, game, filepath.Join(root, "patch.txt"), tracked); err != nil {
		t.Fatal(err)
	}
	if err := setSteamLaunchOptionsForRoots(m, journal, "-tool", []string{steam}); err != nil {
		t.Fatal(err)
	}
	testFiles(t, steam, map[string][]byte{path: []byte("\"broken\" {")})
	if err := restoreFromBackup(journal); err == nil {
		t.Fatal("failed preflight was reported as complete")
	}
	if b, err := os.ReadFile(tracked); err != nil || string(b) != "installed game file" {
		t.Fatal("first attempt touched game files", err)
	}
	testFiles(t, steam, map[string][]byte{path: []byte(steamConfigFixture("\"apps\" { \"550\" { \"LaunchOptions\" \"-tool\" \"Setting\" \"new\" } }"))})
	if err := restoreFromBackup(journal); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(steam, filepath.FromSlash(path)))
	if err != nil || !bytes.Contains(b, []byte("\"-original\" \"Setting\" \"new\"")) {
		t.Fatalf("retry did not preserve unrelated settings: %q %v", b, err)
	}
	if b, err := os.ReadFile(tracked); err != nil || string(b) != "original game file" {
		t.Fatal("retry did not restore game file", err)
	}
}
