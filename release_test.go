package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestLatestReleaseFromVersions(t *testing.T) {
	byVersion := map[string]int{
		"":                         2,
		"0.1":                      1,
		"1.0":                      1,
		"3b991c3":                  1,
		"99a1b2c":                  1,
		"devel":                    3,
		"development":              1,
		"v26.11.26":                10,
		"v26.11.26-1-fedora-dev02": 1,
		"v26.11.26-2":              5,
		"v26.11.26-2-g3b991c3":     2,
		"v26.12.7":                 8,
		"v26.12.7-4":               4,
		"v26.12.7-24-g465e9a8":     3,
		"v26.12.13-1135":           7,
	}

	got := latestReleaseFromVersions(byVersion)
	if got != "v26.12.7-4" {
		t.Errorf("expected latest clean release v26.12.7-4, got %q", got)
	}

	gotNormalized := latestReleaseFromVersions(map[string]int{
		"10.1.0": 3,
		"10.0.9": 5,
	})
	if gotNormalized != "v10.1.0" {
		t.Errorf("expected normalized v10.1.0, got %q", gotNormalized)
	}

	if empty := latestReleaseFromVersions(map[string]int{"devel": 2, "3b991c3": 1}); empty != "" {
		t.Errorf("expected empty string when only non-semver versions exist, got %q", empty)
	}
}

func TestReleaseClientCachingAndFallback(t *testing.T) {
	var hits int32
	var failMode atomic.Bool

	mockGH := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		if failMode.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"tag_name":"26.12.8","html_url":"https://github.com/pieroproietti/penguins-eggs/releases/tag/v26.12.8","assets":[{"name":"penguins-eggs_amd64.deb","download_count":210},{"name":"penguins-eggs_arm64.deb","download_count":45}]}`))
	}))
	defer mockGH.Close()

	rc := NewReleaseClient(40 * time.Millisecond)
	rc.SetAPIURL(mockGH.URL)
	rc.SetHTTPClient(mockGH.Client())

	r1 := rc.LatestRelease()
	if r1.Version != "v26.12.8" || r1.Downloads != 255 || !r1.HasDownloads {
		t.Fatalf("expected v26.12.8 with 255 downloads, got %+v", r1)
	}
	v2 := rc.LatestVersion()
	if v2 != "v26.12.8" {
		t.Fatalf("expected cached v26.12.8, got %q", v2)
	}
	if gotHits := atomic.LoadInt32(&hits); gotHits != 1 {
		t.Errorf("expected 1 HTTP hit due to caching, got %d", gotHits)
	}

	// Expire TTL and simulate GitHub outage: lastGoodInfo (version + downloads) must be preserved
	failMode.Store(true)
	time.Sleep(55 * time.Millisecond)

	r3 := rc.LatestRelease()
	if r3.Version != "v26.12.8" || r3.Downloads != 255 || !r3.HasDownloads {
		t.Errorf("expected last known good release v26.12.8 (255 downloads) on upstream error, got %+v", r3)
	}
	if gotHits := atomic.LoadInt32(&hits); gotHits != 2 {
		t.Errorf("expected 2 HTTP hits after TTL expiration, got %d", gotHits)
	}
}

func TestSummaryHeaderVersionButton(t *testing.T) {
	// 1. Empty summary without version -> shows "Latest Release" without download badge
	emptyHTML := renderHTMLSummary(CensusSummary{})
	emptyHeaderEnd := strings.Index(emptyHTML, "</header>")
	if emptyHeaderEnd == -1 {
		t.Fatalf("expected </header> in empty summary HTML")
	}
	emptyHeader := emptyHTML[:emptyHeaderEnd]
	for _, expected := range []string{
		`href="https://github.com/pieroproietti/penguins-eggs/releases/latest"`,
		`Latest Release`,
		`<a class="btn" href="https://penguins-eggs.net/basket/packages/" target="_blank" rel="noopener noreferrer" title="Direct package downloads (no GitHub required)">`,
		`</svg>Installers</a>`,
		`<a class="btn" href="https://penguins-eggs.net/basket/isos/naked/" target="_blank" rel="noopener noreferrer" title="Direct Naked live ISO downloads (no GitHub required)">`,
		`</svg>ISOs Naked</a>`,
		`<a class="btn" href="https://sourceforge.net/projects/penguins-eggs/files/Isos/colibri/" target="_blank" rel="noopener noreferrer" title="Colibri live ISO downloads on SourceForge">`,
		`</svg>ISOs Colibri</a>`,
	} {
		if !strings.Contains(emptyHeader, expected) {
			t.Errorf("expected empty summary header to contain %q", expected)
		}
	}
	if strings.Contains(emptyHeader, `class="btn-badge"`) {
		t.Errorf("expected empty summary header not to display download badge")
	}
	if strings.Contains(emptyHTML, "files/latest/download") {
		t.Errorf("expected summary HTML not to contain legacy SourceForge latest download link")
	}

	// 2. End-to-end GET /api/census?format=html and ?format=json with mock GitHub release endpoint
	mockGH := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"tag_name":"v26.12.9","assets":[{"download_count":120},{"download_count":38}]}`))
	}))
	defer mockGH.Close()

	tmpDir := t.TempDir()
	srv := NewCensusServer(filepath.Join(tmpDir, "census.jsonl"), "")
	defer srv.Close()
	srv.SetReleaseAPIURL(mockGH.URL)
	srv.SetReleaseClient(mockGH.Client())

	req := httptest.NewRequest(http.MethodGet, "/api/census?format=html", nil)
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", w.Code)
	}

	body := w.Body.String()
	headerEnd := strings.Index(body, "</header>")
	if headerEnd == -1 {
		t.Fatalf("expected </header> in HTML output")
	}
	headerHTML := body[:headerEnd]

	for _, expected := range []string{
		`href="https://github.com/pieroproietti/penguins-eggs/releases/latest"`,
		`Latest: v26.12.9`,
		`class="btn-badge"`,
		`title="158 downloads on GitHub"`,
		`>158</span>`,
		`<a class="btn" href="https://penguins-eggs.net/basket/packages/" target="_blank" rel="noopener noreferrer" title="Direct package downloads (no GitHub required)">`,
		`</svg>Installers</a>`,
		`<a class="btn" href="https://penguins-eggs.net/basket/isos/naked/" target="_blank" rel="noopener noreferrer" title="Direct Naked live ISO downloads (no GitHub required)">`,
		`</svg>ISOs Naked</a>`,
		`<a class="btn" href="https://sourceforge.net/projects/penguins-eggs/files/Isos/colibri/" target="_blank" rel="noopener noreferrer" title="Colibri live ISO downloads on SourceForge">`,
		`</svg>ISOs Colibri</a>`,
	} {
		if !strings.Contains(headerHTML, expected) {
			t.Errorf("expected <header> to contain %q, got:\n%s", expected, headerHTML)
		}
	}
	latestIdx := strings.Index(headerHTML, `href="https://github.com/pieroproietti/penguins-eggs/releases/latest"`)
	packagesIdx := strings.Index(headerHTML, `href="https://penguins-eggs.net/basket/packages/"`)
	nakedIdx := strings.Index(headerHTML, `href="https://penguins-eggs.net/basket/isos/naked/"`)
	colibriIdx := strings.Index(headerHTML, `href="https://sourceforge.net/projects/penguins-eggs/files/Isos/colibri/"`)
	if latestIdx == -1 || packagesIdx == -1 || nakedIdx == -1 || colibriIdx == -1 || !(latestIdx < packagesIdx && packagesIdx < nakedIdx && nakedIdx < colibriIdx) {
		t.Errorf("expected header buttons order Latest (%d) < Installers (%d) < ISOs Naked (%d) < ISOs Colibri (%d)", latestIdx, packagesIdx, nakedIdx, colibriIdx)
	}
	if strings.Contains(headerHTML, "files/latest/download") {
		t.Errorf("expected <header> not to contain legacy SourceForge latest download link, got:\n%s", headerHTML)
	}

	// Verify JSON endpoint also includes latest_downloads
	reqJSON := httptest.NewRequest(http.MethodGet, "/api/census?format=json", nil)
	wJSON := httptest.NewRecorder()
	srv.ServeHTTP(wJSON, reqJSON)
	if wJSON.Code != http.StatusOK {
		t.Fatalf("expected 200 OK for JSON, got %d", wJSON.Code)
	}
	var sum CensusSummary
	if err := json.Unmarshal(wJSON.Body.Bytes(), &sum); err != nil {
		t.Fatalf("failed to decode JSON summary: %v", err)
	}
	if sum.LatestVersion != "v26.12.9" || sum.LatestDownloads != 158 {
		t.Errorf("expected JSON latest_version=v26.12.9 and latest_downloads=158, got version=%q downloads=%d", sum.LatestVersion, sum.LatestDownloads)
	}
}
