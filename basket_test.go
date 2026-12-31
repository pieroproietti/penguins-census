package main

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParsePackageFilenameVersionAndMatching(t *testing.T) {
	targetInitial := parseReleaseTagVersion("v26.12.23")
	if !targetInitial.IsValid() || targetInitial.EffectiveRev() != 1 {
		t.Fatalf("unexpected parsed tag for v26.12.23: %+v", targetInitial)
	}

	matchingInitial := []string{
		"eggs-setup-26.12.23-amd64",
		"eggs-setup-26.12.23-arm64",
		"eggs-setup-26.12.23-riscv64",
		"eggs-setup-26.12.23-loong64",
		"eggs-setup-v26.12.23-amd64",
		"eggs-setup-26.12.23-1-amd64",
		"eggs-setup-v26.12.23-1-arm64",
		"eggs-setup_26.12.23_x86_64",
		"eggs-setup-linux-amd64-26.12.23",
		"eggs-setup-26.12.23-386",
		"v26.12.23/eggs-setup-amd64",
		"debs/penguins-eggs_26.12.23-1_amd64.deb",
		"debs/penguins-eggs_26.12.23-1~bpo12+1_arm64.deb",
		"arch/penguins-eggs-26.12.23-1-any.pkg.tar.zst",
		"arch/penguins-eggs-1:26.12.23-1-x86_64.pkg.tar.zst",
		"fedora/penguins-eggs-26.12.23-1.fc41.x86_64.rpm",
		"alpine/penguins-eggs-26.12.23-r0.apk",
		"alpine/penguins-eggs-26.12.23-r1.apk",
		"appimage/penguins-eggs-26.12.23-x86_64.AppImage",
	}
	for _, fn := range matchingInitial {
		pv := parsePackageFilenameVersion(fn)
		if !pv.MatchesTarget(targetInitial) {
			t.Errorf("expected %q (%+v) to match target v26.12.23", fn, pv)
		}
	}

	nonMatchingInitial := []string{
		"eggs-setup-26.12.9-amd64",
		"eggs-setup-26.12.23-2-amd64",
		"eggs-setup-26.12.23-1135-amd64",
		"eggs-setup-26.12.23-1-g465e9a8-amd64",
		"eggs-setup-26.12.23-dev02-amd64",
		"eggs-setup-26.12.23-amd64.sha256",
		"eggs-setup-26.12.23.sha256",
		"eggs-setup-26.12.23-amd64.asc",
		"eggs-setup-26.12.23-amd64.sig",
		"eggs-setup-26.12.23-amd64.txt",
		"penguins-eggs-26.12.23.tar.gz",
		"SHA256SUMS",
		"SHA256SUMS-26.12.23",
		"fresh-eggs.sh",
		"index.html",
		"README.md",
		"v26.12.23/SHA256SUMS",
		"v26.12.23/fresh-eggs.sh",
		"debs/penguins-eggs_26.12.9-1_amd64.deb",
		"debs/penguins-eggs_26.12.23-2_amd64.deb",
		"debs/penguins-eggs_26.12.23-1135_amd64.deb",
		"debs/penguins-eggs_26.12.23-1-g465e9a8_amd64.deb",
		"fedora/penguins-eggs-26.12.23-1-fedora-dev02.x86_64.rpm",
		"debs/penguins-eggs_26.12.23-1_amd64.deb.sha256",
	}
	for _, fn := range nonMatchingInitial {
		pv := parsePackageFilenameVersion(fn)
		if pv.MatchesTarget(targetInitial) {
			t.Errorf("expected %q (%+v) NOT to match target v26.12.23", fn, pv)
		}
	}

	targetRev4 := parseReleaseTagVersion("v26.12.7-4")
	for _, fn := range []string{
		"eggs-setup-26.12.7-4-amd64",
		"eggs-setup-v26.12.7-4-arm64",
		"penguins-eggs_26.12.7-4_amd64.deb",
		"penguins-eggs-26.12.7-4-x86_64.pkg.tar.zst",
		"penguins-eggs-26.12.7-4.x86_64.rpm",
		"penguins-eggs-26.12.7-r4.apk",
		"penguins-eggs-26.12.7_p4-r0.apk",
	} {
		pv := parsePackageFilenameVersion(fn)
		if !pv.MatchesTarget(targetRev4) {
			t.Errorf("expected %q (%+v) to match target v26.12.7-4", fn, pv)
		}
	}
	if parsePackageFilenameVersion("penguins-eggs_26.12.7-1_amd64.deb").MatchesTarget(targetRev4) {
		t.Errorf("expected revision -1 package not to match target v26.12.7-4")
	}
}

func TestBasketTrackerLiveLogRotationAndExistingNakedISOs(t *testing.T) {
	tmpDir := t.TempDir()
	statePath := filepath.Join(tmpDir, "downloads.json")
	logPath := filepath.Join(tmpDir, "basket.log")
	basketRoot := filepath.Join(tmpDir, "basket")

	pkgDir := filepath.Join(basketRoot, "packages", "debs")
	nakedDir := filepath.Join(basketRoot, "isos", "naked", "debian")
	if err := os.MkdirAll(pkgDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(nakedDir, 0755); err != nil {
		t.Fatal(err)
	}

	activeISO := filepath.Join(nakedDir, "egg-of_debian-trixie-naked_amd64.iso")
	obsoleteISO := filepath.Join(nakedDir, "egg-of_debian-bookworm-naked_amd64.iso")
	if err := os.WriteFile(activeISO, []byte("iso-data"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(obsoleteISO, []byte("old-iso-data"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "penguins-eggs_26.12.9-1_amd64.deb"), []byte("deb"), 0644); err != nil {
		t.Fatal(err)
	}

	initialLines := strings.Join([]string{
		// Old version package (must not count towards v26.12.9)
		`2026-12-30T10:00:00Z GET 200 18000000 "-" "/basket/packages/debs/penguins-eggs_26.12.7-4_amd64.deb" "Wget/1.21"`,
		// Latest version packages across distros (3 valid downloads)
		`2026-12-31T10:01:00Z GET 200 18452310 "-" "/basket/packages/debs/penguins-eggs_26.12.9-1_amd64.deb" "Wget/1.21"`,
		`2026-12-31T10:02:00Z GET 200 17100000 "-" "/basket/packages/arch/penguins-eggs-1%3A26.12.9-1-x86_64.pkg.tar.zst" "curl/8.5.0"`,
		`2026-12-31T10:03:00Z GET 200 16500000 "-" "/basket/packages/alpine/penguins-eggs-26.12.9-r0.apk" "Mozilla/5.0"`,
		// Ignored requests: HEAD, 404, bot, 1-byte Range probe, secondary 206 chunk, checksum file
		`2026-12-31T10:04:00Z HEAD 200 0 "-" "/basket/packages/debs/penguins-eggs_26.12.9-1_amd64.deb" "curl/8.5.0"`,
		`2026-12-31T10:05:00Z GET 404 512 "-" "/basket/packages/debs/penguins-eggs_26.12.9-1_amd64.deb" "curl/8.5.0"`,
		`2026-12-31T10:06:00Z GET 200 18452310 "-" "/basket/packages/debs/penguins-eggs_26.12.9-1_amd64.deb" "Mozilla/5.0 (compatible; Googlebot/2.1)"`,
		`2026-12-31T10:07:00Z GET 206 1 "bytes=0-0" "/basket/isos/naked/debian/egg-of_debian-trixie-naked_amd64.iso" "Mozilla/5.0"`,
		`2026-12-31T10:07:01Z GET 206 16777216 "bytes=0-16777215" "/basket/isos/naked/debian/egg-of_debian-trixie-naked_amd64.iso" "Mozilla/5.0"`,
		`2026-12-31T10:07:02Z GET 206 16777216 "bytes=16777216-33554431" "/basket/isos/naked/debian/egg-of_debian-trixie-naked_amd64.iso" "Mozilla/5.0"`,
		`2026-12-31T10:08:00Z GET 200 850000000 "-" "/basket/isos/naked/debian/egg-of_debian-trixie-naked_amd64.iso" "Wget/1.21"`,
		`2026-12-31T10:09:00Z GET 200 820000000 "-" "/basket/isos/naked/debian/egg-of_debian-bookworm-naked_amd64.iso" "Wget/1.21"`,
		`2026-12-31T10:09:30Z GET 200 12000 "-" "/basket/isos/naked/debian/egg-of_debian-trixie-naked_amd64.iso.sha256" "Wget/1.21"`,
	}, "\n") + "\n"

	if err := os.WriteFile(logPath, []byte(initialLines), 0640); err != nil {
		t.Fatal(err)
	}

	bt := NewBasketTracker(statePath, logPath, basketRoot)
	bt.SetScanTTL(0)

	s1 := bt.Stats("v26.12.9")
	if s1.PackagesDownloads != 3 || !s1.HasPackagesDownloads {
		t.Fatalf("expected 3 latest package downloads, got %+v", s1)
	}
	if s1.NakedDownloads != 3 || !s1.HasNakedDownloads {
		t.Fatalf("expected 3 Naked ISO downloads (2 trixie + 1 bookworm), got %+v", s1)
	}

	// Delete obsolete bookworm ISO from disk -> only active trixie ISO (2 downloads) remains counted
	if err := os.Remove(obsoleteISO); err != nil {
		t.Fatal(err)
	}
	s2 := bt.Stats("v26.12.9")
	if s2.NakedDownloads != 2 || !s2.HasNakedDownloads {
		t.Fatalf("expected 2 active Naked ISO downloads after deleting obsolete ISO, got %+v", s2)
	}

	// Simulate logrotate: append one unread line to basket.log, rename to basket.log.1, and create a new basket.log
	f, err := os.OpenFile(logPath, os.O_APPEND|os.O_WRONLY, 0640)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(`2026-12-31T11:00:00Z GET 200 18452310 "-" "/basket/packages/debs/penguins-eggs_26.12.9-1_amd64.deb" "curl/8.5.0"` + "\n")
	_ = f.Close()

	if err := os.Rename(logPath, logPath+".1"); err != nil {
		t.Fatal(err)
	}
	newLogLine := `2026-12-31T11:05:00Z GET 200 850000000 "-" "/basket/isos/naked/debian/egg-of_debian-trixie-naked_amd64.iso" "curl/8.5.0"` + "\n"
	if err := os.WriteFile(logPath, []byte(newLogLine), 0640); err != nil {
		t.Fatal(err)
	}

	s3 := bt.Stats("v26.12.9")
	if s3.PackagesDownloads != 4 || s3.NakedDownloads != 3 {
		t.Fatalf("expected logrotate to preserve unread tail + new file (packages=4, naked=3), got %+v", s3)
	}

	// Reload from persisted downloads.json on a fresh BasketTracker instance
	btReloaded := NewBasketTracker(statePath, logPath, basketRoot)
	btReloaded.SetScanTTL(0)
	s4 := btReloaded.Stats("v26.12.9")
	if s4.PackagesDownloads != 4 || s4.NakedDownloads != 3 {
		t.Fatalf("expected persisted counts (packages=4, naked=3), got %+v", s4)
	}

	// When a new version v26.12.10 is released with 0 downloads yet, old v26.12.9 package counts are excluded
	sNewVer := btReloaded.Stats("v26.12.10")
	if sNewVer.PackagesDownloads != 0 || sNewVer.HasPackagesDownloads {
		t.Fatalf("expected 0 downloads for brand-new version v26.12.10 not yet on disk, got %+v", sNewVer)
	}
}

func TestBasketImportApacheAccessLogsPlainAndGzip(t *testing.T) {
	tmpDir := t.TempDir()
	statePath := filepath.Join(tmpDir, "downloads.json")
	liveLogPath := filepath.Join(tmpDir, "basket.log")
	basketRoot := filepath.Join(tmpDir, "basket")

	if err := os.MkdirAll(filepath.Join(basketRoot, "isos", "naked"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(basketRoot, "isos", "naked", "naked-amd64.iso"), []byte("iso"), 0644); err != nil {
		t.Fatal(err)
	}

	// Live basket.log started at 12:00:00Z
	liveContent := `2026-12-31T12:00:00Z GET 200 18452310 "-" "/basket/packages/penguins-eggs_26.12.23-1_amd64.deb" "Wget/1.21"` + "\n"
	if err := os.WriteFile(liveLogPath, []byte(liveContent), 0640); err != nil {
		t.Fatal(err)
	}

	// Historical rotated gzipped log (.log.2.gz)
	gzPath := filepath.Join(tmpDir, "penguins-eggs_access.log.2.gz")
	var gzBuf bytes.Buffer
	gzw := gzip.NewWriter(&gzBuf)
	_, _ = gzw.Write([]byte(
		`198.51.100.77 - - [29/Dec/2026:15:10:00 +0000] "GET /basket/packages/penguins-eggs_26.12.23-1_amd64.deb HTTP/2.0" 200 18452310 "-" "Mozilla/5.0"` + "\n" +
			`198.51.100.88 - - [29/Dec/2026:16:20:00 +0000] "GET /basket/isos/naked/naked-amd64.iso HTTP/1.1" 200 912345678 "-" "Wget/1.21"` + "\n",
	))
	_ = gzw.Close()
	if err := os.WriteFile(gzPath, gzBuf.Bytes(), 0644); err != nil {
		t.Fatal(err)
	}

	// Current Apache access.log containing 1 pre-cutover download and 1 post-cutover download (12:00:00Z)
	plainPath := filepath.Join(tmpDir, "penguins-eggs_access.log")
	plainLines := strings.Join([]string{
		`203.0.113.15 - - [31/Dec/2026:11:30:00 +0000] "GET /basket/packages/penguins-eggs_26.12.23-1_arm64.deb HTTP/2.0" 200 17500000 "-" "curl/8.5.0"`,
		`203.0.113.99 - - [31/Dec/2026:12:00:00 +0000] "GET /basket/packages/penguins-eggs_26.12.23-1_amd64.deb HTTP/2.0" 200 18452310 "-" "Wget/1.21"`,
	}, "\n") + "\n"
	if err := os.WriteFile(plainPath, []byte(plainLines), 0644); err != nil {
		t.Fatal(err)
	}

	bt := NewBasketTracker(statePath, liveLogPath, basketRoot)
	// Pass plainPath BEFORE gzPath (matching alphabetical glob expansion of access.log, access.log.2.gz)
	rep, err := bt.ImportApacheLogs([]string{plainPath, gzPath})
	if err != nil {
		t.Fatalf("ImportApacheLogs failed: %v", err)
	}
	if rep.PackagesImported != 2 || rep.NakedImported != 1 || rep.SkippedOverlap != 1 {
		t.Fatalf("expected 2 packages, 1 naked, 1 skipped overlap, got %+v", rep)
	}

	// Re-running import on the same files must be idempotent (0 duplicates added)
	rep2, err := bt.ImportApacheLogs([]string{plainPath, gzPath})
	if err != nil {
		t.Fatalf("second ImportApacheLogs failed: %v", err)
	}
	if rep2.PackagesImported != 0 || rep2.NakedImported != 0 {
		t.Fatalf("expected idempotent re-import (0 new downloads), got %+v", rep2)
	}

	// Total packages for v26.12.23 = 1 (live) + 2 (imported) = 3; naked = 1
	stats := bt.Stats("v26.12.23")
	if stats.PackagesDownloads != 3 || stats.NakedDownloads != 1 {
		t.Fatalf("expected total packages=3, naked=1, got %+v", stats)
	}

	// Privacy verification: downloads.json must never store IP addresses
	rawState, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbiddenIP := range []string{"198.51.100.77", "198.51.100.88", "203.0.113.15", "203.0.113.99"} {
		if strings.Contains(string(rawState), forbiddenIP) {
			t.Errorf("privacy violation: persisted state contains IP %s", forbiddenIP)
		}
	}
}

func TestSummaryHeaderPackagesAndNakedBadgesEndToEnd(t *testing.T) {
	mockGH := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"tag_name":"v26.12.23","assets":[{"download_count":140}]}`))
	}))
	defer mockGH.Close()

	tmpDir := t.TempDir()
	basketRoot := filepath.Join(tmpDir, "basket")
	if err := os.MkdirAll(filepath.Join(basketRoot, "packages"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(basketRoot, "isos", "naked"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(basketRoot, "packages", "eggs-setup-26.12.23-amd64"), []byte("elf-binary"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(basketRoot, "isos", "naked", "egg-of_debian-trixie-naked_amd64.iso"), []byte("iso"), 0644); err != nil {
		t.Fatal(err)
	}

	basketLogPath := filepath.Join(tmpDir, "basket.log")
	logLines := strings.Join([]string{
		`2026-12-31T12:01:00Z GET 200 24452310 "-" "/basket/packages/eggs-setup-26.12.23-amd64"`,
		`2026-12-31T12:02:00Z GET 200 22452310 "-" "/basket/packages/eggs-setup-26.12.23-arm64"`,
		`2026-12-31T12:02:15Z GET 200 8192 "-" "/basket/packages/fresh-eggs.sh"`,
		`2026-12-31T12:02:30Z GET 200 8192 "-" "/basket/packages/eggs-setup-26.12.23-amd64.sha256"`,
		`2026-12-31T12:03:00Z GET 200 900000000 "-" "/basket/isos/naked/egg-of_debian-trixie-naked_amd64.iso"`,
	}, "\n") + "\n"
	if err := os.WriteFile(basketLogPath, []byte(logLines), 0640); err != nil {
		t.Fatal(err)
	}

	srv := NewCensusServer(filepath.Join(tmpDir, "census.jsonl"), "")
	defer srv.Close()
	srv.SetReleaseAPIURL(mockGH.URL)
	srv.SetReleaseClient(mockGH.Client())
	srv.SetBasketDir(basketRoot)
	srv.SetBasketLogPath(basketLogPath)

	// Verify HTML output
	reqHTML := httptest.NewRequest(http.MethodGet, "/api/census?format=html", nil)
	wHTML := httptest.NewRecorder()
	srv.ServeHTTP(wHTML, reqHTML)
	if wHTML.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", wHTML.Code)
	}
	htmlBody := wHTML.Body.String()
	for _, expected := range []string{
		`title="140 downloads on GitHub"`,
		`title="2 latest release package downloads on penguins-eggs.net"`,
		`>2</span></a>`,
		`title="1 active Naked ISO downloads on penguins-eggs.net"`,
		`>1</span></a>`,
	} {
		if !strings.Contains(htmlBody, expected) {
			t.Errorf("expected HTML summary header to contain %q", expected)
		}
	}

	// Verify JSON output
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
	if sum.LatestDownloads != 140 || sum.PackagesDownloads != 2 || sum.NakedDownloads != 1 {
		t.Errorf("expected latest=140, packages=2, naked=1, got latest=%d packages=%d naked=%d",
			sum.LatestDownloads, sum.PackagesDownloads, sum.NakedDownloads)
	}
}

func TestBasketV1StateMigrationBackfillsStandaloneExecutablesWithoutDuplicatingNaked(t *testing.T) {
	tmpDir := t.TempDir()
	statePath := filepath.Join(tmpDir, "downloads.json")
	liveLogPath := filepath.Join(tmpDir, "basket.log")
	accessLogPath := filepath.Join(tmpDir, "penguins-eggs_access.log")
	basketRoot := filepath.Join(tmpDir, "basket")

	pkgDir := filepath.Join(basketRoot, "packages")
	nakedDir := filepath.Join(basketRoot, "isos", "naked")
	if err := os.MkdirAll(pkgDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(nakedDir, 0755); err != nil {
		t.Fatal(err)
	}

	installerBin := filepath.Join(pkgDir, "eggs-setup-26.12.23-amd64")
	if err := os.WriteFile(installerBin, []byte("static-go-installer"), 0755); err != nil {
		t.Fatal(err)
	}
	// Also create an unversioned symlink pointing to the latest executable
	if err := os.Symlink("eggs-setup-26.12.23-amd64", filepath.Join(pkgDir, "eggs-setup-amd64")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nakedDir, "naked-amd64.iso"), []byte("iso"), 0644); err != nil {
		t.Fatal(err)
	}

	// Simulate live basket.log that was already read up to EOF by v1 (which skipped eggs-setup-*)
	liveContent := strings.Join([]string{
		`2026-12-31T12:10:00Z GET 200 24500000 "-" "/basket/packages/eggs-setup-26.12.23-amd64" "curl/8.5.0"`,
		`2026-12-31T12:15:00Z GET 200 900000000 "-" "/basket/isos/naked/naked-amd64.iso" "Wget/1.21"`,
		`2026-12-31T12:20:00Z GET 200 24500000 "-" "/basket/packages/eggs-setup-amd64" "curl/8.5.0"`,
	}, "\n") + "\n"
	if err := os.WriteFile(liveLogPath, []byte(liveContent), 0640); err != nil {
		t.Fatal(err)
	}
	liveFI, err := os.Stat(liveLogPath)
	if err != nil {
		t.Fatal(err)
	}

	// Simulate v1 downloads.json persisted after running -import-log on v1
	v1State := basketDownloadsState{
		UpdatedAt:        "2026-12-31T12:21:00Z",
		FirstBasketLogAt: "2026-12-31T12:15:00Z",
		ImportedUpTo:     "2026-12-31T11:50:00Z",
		Packages:         map[string]int{},
		Naked: map[string]int{
			"naked-amd64.iso": 5, // 4 imported + 1 live in v1
		},
		LogCursor: basketLogCursor{
			Path:   liveLogPath,
			Inode:  fileInode(liveFI),
			Offset: liveFI.Size(),
		},
	}
	v1Bytes, err := json.Marshal(v1State)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(statePath, v1Bytes, 0640); err != nil {
		t.Fatal(err)
	}

	// Historical access.log containing both Naked ISO downloads (already imported in v1) and eggs-setup-* downloads
	accessContent := strings.Join([]string{
		`198.51.100.10 - - [30/Dec/2026:09:00:00 +0000] "GET /basket/packages/eggs-setup-26.12.23-amd64 HTTP/2.0" 200 24500000 "-" "curl/8.5.0"`,
		`198.51.100.11 - - [30/Dec/2026:10:00:00 +0000] "GET /basket/packages/eggs-setup-26.12.23-riscv64 HTTP/2.0" 200 23100000 "-" "Wget/1.21"`,
		`198.51.100.12 - - [31/Dec/2026:11:50:00 +0000] "GET /basket/isos/naked/naked-amd64.iso HTTP/1.1" 200 900000000 "-" "Wget/1.21"`,
		// Post-cutover line at 12:10:00Z (already in live basket.log, must not be double-counted!)
		`198.51.100.13 - - [31/Dec/2026:12:10:00 +0000] "GET /basket/packages/eggs-setup-26.12.23-amd64 HTTP/2.0" 200 24500000 "-" "curl/8.5.0"`,
	}, "\n") + "\n"
	if err := os.WriteFile(accessLogPath, []byte(accessContent), 0644); err != nil {
		t.Fatal(err)
	}

	bt := NewBasketTracker(statePath, liveLogPath, basketRoot)
	bt.SetScanTTL(0)

	// 1. Even before re-running -import-log, Stats() automatically recovers the 2 live basket.log executable downloads!
	sBeforeImport := bt.Stats("v26.12.23")
	if sBeforeImport.PackagesDownloads != 2 || sBeforeImport.NakedDownloads != 5 {
		t.Fatalf("expected live backfill packages=2 (versioned + symlink), naked=5, got %+v", sBeforeImport)
	}

	// 2. Running -import-log imports the 2 historical eggs-setup-* downloads while skipping the already-imported Naked ISO
	// and the 12:10:00Z overlap with basket.log!
	rep, err := bt.ImportApacheLogs([]string{accessLogPath})
	if err != nil {
		t.Fatalf("ImportApacheLogs failed: %v", err)
	}
	if rep.PackagesImported != 2 || rep.NakedImported != 0 || rep.SkippedOverlap != 2 {
		t.Fatalf("expected PackagesImported=2, NakedImported=0, SkippedOverlap=2, got %+v", rep)
	}

	sAfterImport := bt.Stats("v26.12.23")
	if sAfterImport.PackagesDownloads != 4 || sAfterImport.NakedDownloads != 5 {
		t.Fatalf("expected total packages=4, naked=5 after migration + import, got %+v", sAfterImport)
	}

	// 3. Re-running -import-log again is completely idempotent
	repAgain, err := bt.ImportApacheLogs([]string{accessLogPath})
	if err != nil {
		t.Fatalf("second ImportApacheLogs failed: %v", err)
	}
	if repAgain.PackagesImported != 0 || repAgain.NakedImported != 0 {
		t.Fatalf("expected idempotent re-import (0 new), got %+v", repAgain)
	}
}

func TestCompanionToolsDoNotOverrideEggsPackageVersionAndCacheInvalidatesOnDownload(t *testing.T) {
	mockGH := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"tag_name":"v26.12.30","assets":[{"download_count":95}]}`))
	}))
	defer mockGH.Close()

	tmpDir := t.TempDir()
	basketRoot := filepath.Join(tmpDir, "basket")
	pkgDir := filepath.Join(basketRoot, "packages")
	nakedDir := filepath.Join(basketRoot, "isos", "naked")
	if err := os.MkdirAll(pkgDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(nakedDir, 0755); err != nil {
		t.Fatal(err)
	}

	// Reproduce exact server layout: eggs-setup-26.12.30-* alongside newer lab-setup-amd64-26.12.31
	for _, fn := range []string{
		"eggs-setup-26.12.30-amd64",
		"eggs-setup-26.12.30-arm64",
		"eggs-setup-26.12.30-loong64",
		"eggs-setup-26.12.30-riscv64",
		"lab-setup-amd64-26.12.31",
	} {
		if err := os.WriteFile(filepath.Join(pkgDir, fn), []byte("elf-binary"), 0755); err != nil {
			t.Fatal(err)
		}
	}

	basketLogPath := filepath.Join(tmpDir, "basket.log")
	initialLog := strings.Join([]string{
		`2026-12-31T12:42:32Z GET 200 19439800 "-" "/basket/packages/eggs-setup-26.12.30-amd64" "Mozilla/5.0"`,
		`2026-12-31T13:31:02Z GET 200 18612408 "-" "/basket/packages/eggs-setup-26.12.30-arm64" "Mozilla/5.0"`,
	}, "\n") + "\n"
	if err := os.WriteFile(basketLogPath, []byte(initialLog), 0640); err != nil {
		t.Fatal(err)
	}

	srv := NewCensusServer(filepath.Join(tmpDir, "census.jsonl"), "")
	defer srv.Close()
	srv.SetReleaseAPIURL(mockGH.URL)
	srv.SetReleaseClient(mockGH.Client())
	srv.SetBasketDir(basketRoot)
	srv.SetBasketLogPath(basketLogPath)

	// 1. Initial GET populates queryCache and counts both eggs-setup-26.12.30-* downloads despite lab-setup-amd64-26.12.31
	req1 := httptest.NewRequest(http.MethodGet, "/api/census?format=json", nil)
	w1 := httptest.NewRecorder()
	srv.ServeHTTP(w1, req1)
	if w1.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", w1.Code)
	}
	var sum1 CensusSummary
	if err := json.Unmarshal(w1.Body.Bytes(), &sum1); err != nil {
		t.Fatal(err)
	}
	if sum1.PackagesDownloads != 2 || sum1.LatestVersion != "v26.12.30" {
		t.Fatalf("expected packages_downloads=2 for v26.12.30, got packages=%d version=%q", sum1.PackagesDownloads, sum1.LatestVersion)
	}

	// 2. Appending new downloads to basket.log must immediately invalidate queryCache on the next GET
	f, err := os.OpenFile(basketLogPath, os.O_APPEND|os.O_WRONLY, 0640)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(
		`2026-12-31T16:09:25Z GET 200 19439800 "-" "/basket/packages/eggs-setup-26.12.30-amd64" "curl/7.68.0"` + "\n" +
			`2026-12-31T16:10:00Z GET 200 30261432 "-" "/basket/packages/lab-setup-amd64-26.12.31" "curl/7.68.0"` + "\n",
	)
	_ = f.Close()

	req2 := httptest.NewRequest(http.MethodGet, "/api/census?format=json", nil)
	w2 := httptest.NewRecorder()
	srv.ServeHTTP(w2, req2)
	var sum2 CensusSummary
	if err := json.Unmarshal(w2.Body.Bytes(), &sum2); err != nil {
		t.Fatal(err)
	}
	if sum2.PackagesDownloads != 4 {
		t.Fatalf("expected immediate cache invalidation and packages_downloads=4 (3 eggs + 1 lab-setup), got %d", sum2.PackagesDownloads)
	}
}
