/*
 * penguins-census - Copyright (C) 2026-2026 Piero Proietti
 * Author: Piero Proietti <piero.proietti@gmail.com>
 * https://penguins-eggs.net
 *
 * This file is part of penguins-census.
 * Released under the GNU GPL v3 license.
 */

package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestConcurrentWrites(t *testing.T) {
	tmpDir := t.TempDir()
	srv := NewCensusServer(filepath.Join(tmpDir, "census.jsonl"), "")
	defer srv.Close()

	const workers = 20
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func() {
			defer wg.Done()
			body := `{"uuid":"concurrent-uuid","eggs_version":"10.0.0","action":"remaster","distro":{"id":"ubuntu"},"system":{"arch":"amd64"}}`
			req := httptest.NewRequest(http.MethodPost, "/api/census", strings.NewReader(body))
			w := httptest.NewRecorder()
			srv.ServeHTTP(w, req)
			if w.Code != http.StatusOK {
				t.Errorf("concurrent POST failed with %d", w.Code)
			}
		}()
	}
	wg.Wait()

	req := httptest.NewRequest(http.MethodGet, "/api/census", nil)
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, req)

	var summary CensusSummary
	if err := json.Unmarshal(w.Body.Bytes(), &summary); err != nil {
		t.Fatalf("failed to decode summary: %v", err)
	}
	if summary.TotalEvents != workers || summary.UniqueMachines != 1 {
		t.Fatalf("expected %d events and 1 unique machine, got %+v", workers, summary)
	}
}

func TestResetCensusData(t *testing.T) {
	tmpDir := t.TempDir()
	dataFile := filepath.Join(tmpDir, "census.jsonl")

	// Reset on non-existent file should succeed without creating a file
	if err := resetCensusData(dataFile); err != nil {
		t.Fatalf("expected nil error on missing file, got %v", err)
	}
	if _, err := os.Stat(dataFile); !os.IsNotExist(err) {
		t.Fatalf("expected missing file to stay uncreated after reset")
	}

	srv := NewCensusServer(dataFile, "")
	defer srv.Close()

	// Post an event
	body := `{"uuid":"u-reset","eggs_version":"10.1.0","action":"remaster","distro":{"id":"debian"},"system":{"arch":"amd64"}}`
	reqPost := httptest.NewRequest(http.MethodPost, "/api/census", strings.NewReader(body))
	wPost := httptest.NewRecorder()
	srv.ServeHTTP(wPost, reqPost)
	if wPost.Code != http.StatusOK {
		t.Fatalf("POST failed: %d", wPost.Code)
	}

	// Reset census data
	if err := resetCensusData(dataFile); err != nil {
		t.Fatalf("resetCensusData failed: %v", err)
	}

	// Verify file is truncated to 0 bytes, reload in-memory store, and verify GET returns 0 counts
	info, err := os.Stat(dataFile)
	if err != nil {
		t.Fatalf("stat failed after reset: %v", err)
	}
	if info.Size() != 0 {
		t.Fatalf("expected 0 bytes after reset, got %d", info.Size())
	}
	if err := srv.Reload(); err != nil {
		t.Fatalf("Reload after reset failed: %v", err)
	}

	reqGet := httptest.NewRequest(http.MethodGet, "/api/census?format=json", nil)
	wGet := httptest.NewRecorder()
	srv.ServeHTTP(wGet, reqGet)
	var summary CensusSummary
	if err := json.Unmarshal(wGet.Body.Bytes(), &summary); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	if summary.TotalEvents != 0 || summary.UniqueMachines != 0 {
		t.Fatalf("expected 0 events after reset, got %+v", summary)
	}
	if len(summary.RecentEvents) != 0 {
		t.Fatalf("expected 0 recent events after reset, got %d", len(summary.RecentEvents))
	}
}

func TestClonesByAction(t *testing.T) {
	tmpDir := t.TempDir()
	srv := NewCensusServer(filepath.Join(tmpDir, "census.jsonl"), "")
	defer srv.Close()

	events := []string{
		`{"uuid":"u1","action":"remaster","options":{"clone":true}}`,
		`{"uuid":"u2","action":"remaster","options":{"clone":false}}`,
		`{"uuid":"u3","action":"sysinstall","options":{"clone":true}}`,
		`{"uuid":"u4","action":"sysinstall","options":{"clone":true}}`,
		`{"uuid":"u5","action":"sysinstall","options":{"clone":false}}`,
	}
	for _, ev := range events {
		req := httptest.NewRequest(http.MethodPost, "/api/census", strings.NewReader(ev))
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("POST failed: %d", w.Code)
		}
	}

	// 1. JSON
	reqGet := httptest.NewRequest(http.MethodGet, "/api/census?format=json", nil)
	wGet := httptest.NewRecorder()
	srv.ServeHTTP(wGet, reqGet)
	if wGet.Code != http.StatusOK {
		t.Fatalf("GET failed: %d", wGet.Code)
	}
	var sum CensusSummary
	if err := json.Unmarshal(wGet.Body.Bytes(), &sum); err != nil {
		t.Fatalf("JSON decode error: %v", err)
	}
	if sum.RemasterClones != 1 {
		t.Errorf("expected remaster_clones=1, got %d", sum.RemasterClones)
	}
	if sum.SysinstallClones != 2 {
		t.Errorf("expected sysinstall_clones=2, got %d", sum.SysinstallClones)
	}

	// 2. TXT
	reqTxt := httptest.NewRequest(http.MethodGet, "/api/census?format=txt", nil)
	wTxt := httptest.NewRecorder()
	srv.ServeHTTP(wTxt, reqTxt)
	txt := wTxt.Body.String()
	if !strings.Contains(txt, "- Remasters/Clones:    2/1") {
		t.Errorf("expected TXT to contain '- Remasters/Clones:    2/1', got:\n%s", txt)
	}
	if !strings.Contains(txt, "- Sysinstalls/Clones:  3/2") {
		t.Errorf("expected TXT to contain '- Sysinstalls/Clones:  3/2', got:\n%s", txt)
	}

	// 3. HTML
	reqHTML := httptest.NewRequest(http.MethodGet, "/api/census?format=html", nil)
	wHTML := httptest.NewRecorder()
	srv.ServeHTTP(wHTML, reqHTML)
	html := wHTML.Body.String()
	if !strings.Contains(html, "Remasters/Clones") || !strings.Contains(html, "Sysinstalls/Clones") {
		t.Errorf("expected HTML to contain both clone cards")
	}
	if !strings.Contains(html, "2/1") || !strings.Contains(html, "3/2") {
		t.Errorf("expected HTML to contain '2/1' and '3/2'")
	}
}

func TestRecentEventsLimitAndOrder(t *testing.T) {
	tmpDir := t.TempDir()
	srv := NewCensusServer(filepath.Join(tmpDir, "census.jsonl"), "")
	defer srv.Close()

	// Post 12 events in sequence to test limit of 10
	distros := []string{
		"debian", "ubuntu", "arch", "fedora", "manjaro",
		"opensuse", "void", "alpine", "gentoo", "kali",
		"mint", "popos",
	}
	for i, d := range distros {
		action := "remaster"
		if i%2 == 1 {
			action = "sysinstall"
		}
		ev := fmt.Sprintf(`{"uuid":"u%d","eggs_version":"10.0","action":%q,"distro":{"id":%q},"system":{"desktop":"desktop%d"}}`,
			i+1, action, d, i+1)
		req := httptest.NewRequest(http.MethodPost, "/api/census", strings.NewReader(ev))
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("POST failed: %d", w.Code)
		}
	}

	// Verify JSON format has exactly 10 recent events: popos down to arch
	reqGet := httptest.NewRequest(http.MethodGet, "/api/census?format=json", nil)
	wGet := httptest.NewRecorder()
	srv.ServeHTTP(wGet, reqGet)
	if wGet.Code != http.StatusOK {
		t.Fatalf("GET failed: %d", wGet.Code)
	}

	var sum CensusSummary
	if err := json.Unmarshal(wGet.Body.Bytes(), &sum); err != nil {
		t.Fatalf("JSON decode error: %v", err)
	}
	if sum.TotalEvents != 12 {
		t.Fatalf("expected 12 total events, got %d", sum.TotalEvents)
	}
	if len(sum.RecentEvents) != 10 {
		t.Fatalf("expected 10 recent events, got %d", len(sum.RecentEvents))
	}
	if len(sum.RecentSysinstalls) != 6 {
		t.Fatalf("expected 6 recent sysinstalls, got %d", len(sum.RecentSysinstalls))
	}
	if len(sum.RecentRemasters) != 6 {
		t.Fatalf("expected 6 recent remasters, got %d", len(sum.RecentRemasters))
	}
	if sum.RecentSysinstalls[0].Distro != "popos" || !sum.RecentSysinstalls[0].Sysinstall {
		t.Errorf("expected 1st recent sysinstall to be popos, got %+v", sum.RecentSysinstalls[0])
	}
	if sum.RecentRemasters[0].Distro != "mint" || !sum.RecentRemasters[0].Remaster {
		t.Errorf("expected 1st recent remaster to be mint, got %+v", sum.RecentRemasters[0])
	}

	// 1st recent event should be popos (from 12th event)
	if sum.RecentEvents[0].Distro != "popos" || sum.RecentEvents[0].Desktop != "desktop12" ||
		sum.RecentEvents[0].EggsVersion != "10.0" ||
		sum.RecentEvents[0].Remaster || !sum.RecentEvents[0].Sysinstall {
		t.Errorf("expected 1st recent event to be popos/sysinstall with version 10.0, got %+v", sum.RecentEvents[0])
	}
	// Verify date format
	if sum.RecentEvents[0].Date == "" {
		t.Errorf("expected non-empty date in recent_events[0]")
	}
	if _, err := time.Parse("2006-01-02 15:04:05", sum.RecentEvents[0].Date); err != nil {
		t.Errorf("expected date formatted as 'YYYY-MM-DD HH:MM:SS', got %q", sum.RecentEvents[0].Date)
	}

	// 2nd recent event should be mint (from 11th event)
	if sum.RecentEvents[1].Distro != "mint" || sum.RecentEvents[1].Desktop != "desktop11" ||
		sum.RecentEvents[1].EggsVersion != "10.0" ||
		!sum.RecentEvents[1].Remaster || sum.RecentEvents[1].Sysinstall {
		t.Errorf("expected 2nd recent event to be mint/remaster with version 10.0, got %+v", sum.RecentEvents[1])
	}

	// 10th recent event should be arch (from 3rd event)
	if sum.RecentEvents[9].Distro != "arch" || sum.RecentEvents[9].Desktop != "desktop3" ||
		sum.RecentEvents[9].EggsVersion != "10.0" ||
		!sum.RecentEvents[9].Remaster || sum.RecentEvents[9].Sysinstall {
		t.Errorf("expected 10th recent event to be arch/remaster with version 10.0, got %+v", sum.RecentEvents[9])
	}

	// Verify HTML contains the recent sysinstalls and recent remasters tables with headers and rows
	reqHTML := httptest.NewRequest(http.MethodGet, "/api/census?format=html", nil)
	wHTML := httptest.NewRecorder()
	srv.ServeHTTP(wHTML, reqHTML)
	htmlBody := wHTML.Body.String()
	for _, expected := range []string{
		"Recent Sysinstalls",
		"Recent Remasters",
		`id="recent-sysinstalls"`,
		`id="recent-remasters"`,
		"<th>Date</th>",
		"<th>Arch</th>",
		"<th>Version</th>",
		"<th class=\"center\">Clone</th>",
		"popos",
		"mint",
		"kali",
		"desktop12",
		"10.0",
	} {
		if !strings.Contains(htmlBody, expected) {
			t.Errorf("expected HTML to contain %q", expected)
		}
	}

	// Verify text / markdown output contains Date and Clone headers
	reqTxt := httptest.NewRequest(http.MethodGet, "/api/census?format=txt", nil)
	wTxt := httptest.NewRecorder()
	srv.ServeHTTP(wTxt, reqTxt)
	txtBody := wTxt.Body.String()
	for _, expected := range []string{
		"### Recent Sysinstalls",
		"### Recent Remasters",
		"| Date                | Country | Distro | Desktop | Display Server | Arch    | Version | Clone |",
		"popos",
		"10.0",
		"mint",
	} {
		if !strings.Contains(txtBody, expected) {
			t.Errorf("expected Text to contain %q", expected)
		}
	}
}

func TestTopInstallationsRankingAndDeduplication(t *testing.T) {
	tmpDir := t.TempDir()
	dataFile := filepath.Join(tmpDir, "census.jsonl")

	events := []string{
		`{"timestamp":"2026-10-21T09:00:00Z","uuid":"u1","country":"IT","eggs_version":"v26.10.21","action":"sysinstall","distro":{"id":"openkylin"},"system":{"arch":"amd64","desktop":"cli"}}`,
		`{"timestamp":"2026-10-21T09:01:00Z","uuid":"u1","country":"IT","eggs_version":"v26.10.21","action":"sysinstall","distro":{"id":"openkylin"},"system":{"arch":"amd64","desktop":"cli"}}`,
		`{"timestamp":"2026-10-21T09:02:00Z","uuid":"u2","country":"IT","eggs_version":"v26.10.21","action":"sysinstall","distro":{"id":"openkylin"},"system":{"arch":"amd64","desktop":"cli"}}`,
		`{"timestamp":"2026-10-21T09:03:00Z","uuid":"u3","country":"IT","eggs_version":"v26.10.21","action":"sysinstall","distro":{"id":"debian"},"system":{"arch":"amd64","desktop":"xfce"}}`,
		`{"timestamp":"2026-10-21T09:04:00Z","uuid":"u4","country":"IT","eggs_version":"v26.10.21","action":"remaster","distro":{"id":"debian"},"system":{"arch":"amd64","desktop":"xfce"}}`,
		`{"timestamp":"2026-10-21T09:05:00Z","uuid":"u5","country":"US","eggs_version":"v26.10.20","action":"sysinstall","distro":{"id":"ubuntu"},"system":{"arch":"amd64","desktop":"gnome"}}`,
		`{"timestamp":"2026-10-21T09:06:00Z","uuid":"u6","country":"DE","eggs_version":"v26.10.19","action":"sysinstall","distro":{"id":"arch"},"system":{"arch":"arm64","desktop":"kde"}}`,
	}

	content := strings.Join(events, "\n") + "\n"
	if err := os.WriteFile(dataFile, []byte(content), 0640); err != nil {
		t.Fatalf("failed to write dataFile: %v", err)
	}

	srv := NewCensusServer(dataFile, "")
	defer srv.Close()

	// 1. Verify JSON summary
	reqJSON := httptest.NewRequest(http.MethodGet, "/api/census?format=json", nil)
	wJSON := httptest.NewRecorder()
	srv.ServeHTTP(wJSON, reqJSON)
	if wJSON.Code != http.StatusOK {
		t.Fatalf("GET json failed: %d", wJSON.Code)
	}

	var summary CensusSummary
	if err := json.Unmarshal(wJSON.Body.Bytes(), &summary); err != nil {
		t.Fatalf("failed to decode JSON: %v", err)
	}

	if len(summary.TopInstallations) != 4 {
		t.Fatalf("expected 4 distinct sysinstall combinations, got %d: %+v", len(summary.TopInstallations), summary.TopInstallations)
	}

	// Top 1 must be openkylin IT with sum_sysinstall = 2
	top1 := summary.TopInstallations[0]
	if top1.Distro != "openkylin" || top1.Country != "IT" || top1.Desktop != "cli" ||
		top1.DisplayServer != "headless/cli" || top1.Arch != "amd64" || top1.EggsVersion != "v26.10.21" || top1.SumSysinstall != 2 {
		t.Errorf("unexpected top 1: %+v", top1)
	}

	// 2. Verify plain text / markdown output omits Top 10 Sysinstalls and orders Recent Remasters before Recent Sysinstalls
	reqTxt := httptest.NewRequest(http.MethodGet, "/api/census?format=txt", nil)
	wTxt := httptest.NewRecorder()
	srv.ServeHTTP(wTxt, reqTxt)
	txtBody := wTxt.Body.String()

	if strings.Contains(txtBody, "### Top 10 Sysinstalls") {
		t.Errorf("expected text report to not contain Top 10 Sysinstalls, got:\n%s", txtBody)
	}

	idxSysClones := strings.Index(txtBody, "- Sysinstalls/Clones:")
	idxCountry := strings.Index(txtBody, "### Country")
	idxRecentSys := strings.Index(txtBody, "### Recent Sysinstalls")
	idxRecentRem := strings.Index(txtBody, "### Recent Remasters")
	if idxRecentSys == -1 || idxRecentRem == -1 || idxCountry == -1 || idxSysClones == -1 || idxRecentRem <= idxSysClones || idxRecentSys <= idxRecentRem || idxRecentSys >= idxCountry {
		t.Errorf("expected Recent Remasters and Recent Sysinstalls to appear right after Sysinstalls/Clones and before Country in text summary")
	}

	// 3. Verify HTML output omits top-sysinstalls and orders recent-remasters before recent-sysinstalls
	reqHTML := httptest.NewRequest(http.MethodGet, "/api/census?format=html", nil)
	wHTML := httptest.NewRecorder()
	srv.ServeHTTP(wHTML, reqHTML)
	htmlBody := wHTML.Body.String()

	idxHTMLSysClones := strings.Index(htmlBody, `id="sysinstalls-clones"`)
	idxHTMLCountry := strings.Index(htmlBody, `id="country"`)
	idxHTMLRecentSys := strings.Index(htmlBody, `id="recent-sysinstalls"`)
	idxHTMLRecentRem := strings.Index(htmlBody, `id="recent-remasters"`)
	if idxHTMLSysClones == -1 || idxHTMLCountry == -1 || idxHTMLRecentSys == -1 || idxHTMLRecentRem == -1 || idxHTMLRecentRem <= idxHTMLSysClones || idxHTMLRecentSys <= idxHTMLRecentRem || idxHTMLRecentSys >= idxHTMLCountry {
		t.Errorf("expected recent-remasters and recent-sysinstalls panels to appear right after sysinstalls-clones card and before country panel in HTML")
	}

	if strings.Contains(htmlBody, `id="top-sysinstalls"`) || strings.Contains(htmlBody, "Top 10 Sysinstalls") {
		t.Errorf("expected HTML to not contain top-sysinstalls panel")
	}
	if !strings.Contains(htmlBody, "openkylin") {
		t.Errorf("expected HTML to contain openkylin")
	}
}

func TestTopInstallationsFromDirectory(t *testing.T) {
	logDir := t.TempDir()

	file1 := filepath.Join(logDir, "day1.jsonl")
	file2 := filepath.Join(logDir, "day2.jsonl")

	data1 := `{"uuid":"uuid-a","country":"FR","eggs_version":"v26.10.21","action":"sysinstall","distro":{"id":"debian"},"system":{"arch":"amd64","desktop":"xfce"}}` + "\n"
	data2 := `{"uuid":"uuid-b","country":"FR","eggs_version":"v26.10.21","action":"sysinstall","distro":{"id":"debian"},"system":{"arch":"amd64","desktop":"xfce"}}` + "\n"

	if err := os.WriteFile(file1, []byte(data1), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file2, []byte(data2), 0644); err != nil {
		t.Fatal(err)
	}

	summary, err := loadCensusSummary(logDir)
	if err != nil {
		t.Fatalf("loadCensusSummary failed on directory: %v", err)
	}

	if summary.TotalEvents != 2 {
		t.Fatalf("expected 2 total events, got %d", summary.TotalEvents)
	}
	if len(summary.TopInstallations) != 1 {
		t.Fatalf("expected 1 top installation group, got %d", len(summary.TopInstallations))
	}
	if summary.TopInstallations[0].SumSysinstall != 2 {
		t.Fatalf("expected sum_sysinstall=2, got %d", summary.TopInstallations[0].SumSysinstall)
	}
}

func TestCommunityDecouplingFromCensusTelemetry(t *testing.T) {
	tmpDir := t.TempDir()
	dataFile := filepath.Join(tmpDir, "census.jsonl")
	commDir := filepath.Join(tmpDir, "community")

	srv := NewCensusServer(dataFile, "")
	srv.SetCommunityDir(commDir)

	// 1. Post census telemetry to /api/census with extra community-like fields
	censusPayload := `{
		"uuid": "census-uuid-12345",
		"eggs_version": "v26.10.23",
		"action": "remaster",
		"distro": {"id": "debian", "codename": "trixie"},
		"system": {"arch": "amd64", "desktop": "xfce", "display_server": "x11"},
		"options": {"clone": false},
		"nickname": "rogue-field",
		"community": {"nickname": "should-not-persist-in-census"}
	}`
	reqCensus := httptest.NewRequest(http.MethodPost, "/api/census", strings.NewReader(censusPayload))
	reqCensus.Header.Set("Content-Type", "application/json")
	wCensus := httptest.NewRecorder()
	srv.ServeHTTP(wCensus, reqCensus)

	if wCensus.Code != http.StatusOK {
		t.Fatalf("expected 200 on census POST, got %d", wCensus.Code)
	}

	// Read census.jsonl line: verify NO rogue community field was saved
	censusLineBytes, err := os.ReadFile(dataFile)
	if err != nil {
		t.Fatalf("failed to read census file: %v", err)
	}
	censusLine := string(censusLineBytes)
	if strings.Contains(censusLine, "should-not-persist-in-census") || strings.Contains(censusLine, "rogue-field") {
		t.Errorf("census.jsonl is contaminated with community data: %s", censusLine)
	}
	if !strings.Contains(censusLine, `"uuid":"census-uuid-12345"`) || !strings.Contains(censusLine, `"action":"remaster"`) {
		t.Errorf("census.jsonl missing valid telemetry: %s", censusLine)
	}

	// 2. Post community profile to /api/community
	authorID := ComputeAuthorID("user@domain.com")
	commPayload := `{
		"author_id": "` + authorID + `",
		"uuid": "community-uuid-99999"
	}`
	reqComm := httptest.NewRequest(http.MethodPost, "/api/community", strings.NewReader(commPayload))
	reqComm.Header.Set("Content-Type", "application/json")
	wComm := httptest.NewRecorder()
	srv.ServeHTTP(wComm, reqComm)

	if wComm.Code != http.StatusOK && wComm.Code != http.StatusCreated {
		t.Fatalf("expected 200 or 201 on community POST, got %d", wComm.Code)
	}

	// Verify community file exists separately
	commFile := filepath.Join(commDir, authorID+".json")
	if _, err := os.Stat(commFile); err != nil {
		t.Fatalf("expected community file at %s: %v", commFile, err)
	}

	// Verify census file has not received community profile
	censusLineBytesAfter, _ := os.ReadFile(dataFile)
	if strings.Contains(string(censusLineBytesAfter), authorID) || strings.Contains(string(censusLineBytesAfter), "community-uuid-99999") {
		t.Errorf("census.jsonl contains community profile data: %s", string(censusLineBytesAfter))
	}

	// Verify /api/census reports do not include community uuid or profile
	reqRep := httptest.NewRequest(http.MethodGet, "/api/census?format=txt", nil)
	wRep := httptest.NewRecorder()
	srv.ServeHTTP(wRep, reqRep)
	repTxt := wRep.Body.String()
	if strings.Contains(repTxt, authorID) {
		t.Errorf("census text report contains community profile data: %s", repTxt)
	}
}

func TestTokenGenerationAndStorage(t *testing.T) {
	rawToken, tokenHash, err := GenerateArtisanToken()
	if err != nil {
		t.Fatalf("GenerateArtisanToken error: %v", err)
	}
	if !strings.HasPrefix(rawToken, "egg_pat_") {
		t.Fatalf("expected egg_pat_ prefix, got %s", rawToken)
	}
	if len(rawToken) != 8+64 {
		t.Fatalf("expected 72 char token, got %d", len(rawToken))
	}
	if HashArtisanToken(rawToken) != tokenHash {
		t.Fatalf("HashArtisanToken mismatch")
	}

	tmpDir := t.TempDir()
	commDir := filepath.Join(tmpDir, "community")
	srv := NewCensusServer(filepath.Join(tmpDir, "census.jsonl"), "")
	srv.SetCommunityDir(commDir)

	// Test profile storage using AuthorID
	prof := CommunityProfile{
		AuthorID:     "artisan-test-id",
		ClaimedUUIDs: []string{"artisan-test-uuid"},
		TokenHash:    tokenHash,
		Enabled:      true,
	}
	if err := srv.saveCommunityProfile(prof); err != nil {
		t.Fatalf("saveCommunityProfile error: %v", err)
	}

	// Verify file is saved as <author_id>.json
	if _, err := os.Stat(filepath.Join(commDir, "artisan-test-id.json")); err != nil {
		t.Fatalf("expected file artisan-test-id.json to exist: %v", err)
	}

	// Test getCommunityProfile by AuthorID and by claimed UUID
	byID, err := srv.getCommunityProfile("artisan-test-id")
	if err != nil || byID.AuthorID != "artisan-test-id" {
		t.Fatalf("failed getCommunityProfile by AuthorID: %v", err)
	}
	byUUID, err := srv.getCommunityProfile("artisan-test-uuid")
	if err != nil || byUUID.AuthorID != "artisan-test-id" {
		t.Fatalf("failed getCommunityProfile by UUID: %v", err)
	}

	// Test claimUUIDForAuthor stealing machine from another author
	prof2 := CommunityProfile{
		AuthorID:     "artisan-stealer-id",
		ClaimedUUIDs: []string{},
		TokenHash:    tokenHash,
		Enabled:      true,
	}
	if err := srv.saveCommunityProfile(prof2); err != nil {
		t.Fatalf("save prof2 error: %v", err)
	}
	if err := srv.claimUUIDForAuthor("artisan-stealer-id", "artisan-test-uuid"); err != nil {
		t.Fatalf("claimUUIDForAuthor error: %v", err)
	}
	orig, _ := srv.getCommunityProfile("artisan-test-id")
	if len(orig.ClaimedUUIDs) != 0 {
		t.Errorf("expected original author to lose claimed UUID, got: %v", orig.ClaimedUUIDs)
	}

	// Test findProfileByToken
	found, err := srv.findProfileByToken(rawToken)
	if err != nil {
		t.Fatalf("findProfileByToken error: %v", err)
	}
	if found.GetID() != "artisan-test-id" && found.GetID() != "artisan-stealer-id" {
		t.Fatalf("expected matching ID, got %s", found.GetID())
	}

	// Test with invalid token
	_, err = srv.findProfileByToken("egg_pat_invalid")
	if err == nil {
		t.Fatalf("expected error for invalid token, got nil")
	}

	// Test deleteCommunityProfile by AuthorID
	if err := srv.deleteCommunityProfile("artisan-test-id"); err != nil {
		t.Fatalf("delete error: %v", err)
	}
	_, err = srv.getCommunityProfile("artisan-test-id")
	if err == nil {
		t.Fatalf("expected error after delete, got nil")
	}
}

func TestWeeklyGrowthAndTopRemasters(t *testing.T) {
	tmpDir := t.TempDir()
	dataFile := filepath.Join(tmpDir, "census.jsonl")
	lines := strings.Join([]string{
		`{"timestamp":"2026-10-22T10:00:00Z","country":"JP","uuid":"rem-uuid-1111","action":"remaster","distro":{"id":"ubuntu"},"system":{"arch":"arm64","desktop":"xfce"}}`,
		`{"timestamp":"2026-10-23T10:00:00Z","country":"JP","uuid":"rem-uuid-1111","action":"remaster","distro":{"id":"ubuntu"},"system":{"arch":"arm64","desktop":"xfce"}}`,
		`{"timestamp":"2026-11-24T10:00:00Z","country":"JP","uuid":"inst-uuid-2222","parent_id":"rem-uuid-1111","action":"sysinstall","distro":{"id":"ubuntu"},"system":{"arch":"arm64","desktop":"xfce"}}`,
		`{"timestamp":"2026-11-25T10:00:00Z","country":"JP","uuid":"inst-uuid-3333","parent_id":"rem-uuid-1111","action":"sysinstall","distro":{"id":"ubuntu"},"system":{"arch":"arm64","desktop":"xfce"}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(dataFile, []byte(lines), 0644); err != nil {
		t.Fatalf("write census.jsonl: %v", err)
	}

	sum, err := loadCensusSummary(dataFile)
	if err != nil {
		t.Fatalf("loadCensusSummary failed: %v", err)
	}

	if len(sum.WeeklyGrowth) != 2 {
		t.Fatalf("expected 2 weekly buckets, got %d", len(sum.WeeklyGrowth))
	}
	w1 := sum.WeeklyGrowth[0]
	if w1.WeekStart != "2026-10-19" || w1.Events != 2 || w1.Remasters != 2 || w1.NewMachines != 1 {
		t.Errorf("unexpected W1 bucket: %+v", w1)
	}
	w2 := sum.WeeklyGrowth[1]
	if w2.WeekStart != "2026-11-23" || w2.Events != 2 || w2.Sysinstalls != 2 || w2.NewMachines != 2 {
		t.Errorf("unexpected W2 bucket: %+v", w2)
	}

	if len(sum.TopRemasters) != 1 {
		t.Fatalf("expected 1 top remaster, got %d", len(sum.TopRemasters))
	}
	tr := sum.TopRemasters[0]
	if tr.ParentID != "rem-uuid-1111" || tr.Installs != 2 || tr.Country != "JP" || tr.Distro != "ubuntu" || tr.Arch != "arm64" {
		t.Errorf("unexpected top remaster: %+v", tr)
	}

	htmlOut := renderHTMLSummary(sum)
	for _, want := range []string{`id="weekly-growth"`, `>Weekly</a>`, `id="top-remasters"`, `>Most installed respin</a>`, "2026-10-19 .. 2026-10-25", "rem-uuid", `title="Filter by arch: arm64">arm64</a>`} {
		if !strings.Contains(htmlOut, want) {
			t.Errorf("expected HTML output to contain %q", want)
		}
	}

	txtOut := renderTextSummary(sum)
	for _, want := range []string{"### Weekly", "### Daily", "### Most installed respin", "2026-10-19 .. 2026-10-25", "rem-uuid"} {
		if !strings.Contains(txtOut, want) {
			t.Errorf("expected text output to contain %q", want)
		}
	}
}

func TestDailyGrowthLastWeek(t *testing.T) {
	// 2026-12-19 is a Saturday; 7 days prior (2026-12-12) is the previous Saturday (8 buckets total)
	refNow := time.Date(2026, 12, 19, 16, 0, 0, 0, time.UTC)

	raw := []CensusRecord{
		// Older than 7 previous days (2026-12-10): outside daily window; uuid-old should NOT count as new machine later
		{Timestamp: "2026-12-10T10:00:00Z", Country: "IT", UUID: "uuid-old", Action: "remaster", Distro: DistroInfo{ID: "debian"}},
		// First bucket in 8-day window: previous Saturday (2026-12-12) -> 2 events, 1 new machine (uuid-sat0; uuid-old is old)
		{Timestamp: "2026-12-12T11:00:00Z", Country: "IT", UUID: "uuid-old", Action: "remaster", Distro: DistroInfo{ID: "debian"}},
		{Timestamp: "2026-12-12T15:00:00Z", Country: "FR", UUID: "uuid-sat0", Action: "sysinstall", Distro: DistroInfo{ID: "ubuntu"}},
		// Friday (2026-12-18): 3 events (1 remaster on uuid-old, 1 remaster on uuid-y1, 1 sysinstall on uuid-y2) -> 2 new machines
		{Timestamp: "2026-12-18T08:30:00Z", Country: "IT", UUID: "uuid-old", Action: "remaster", Distro: DistroInfo{ID: "debian"}},
		{Timestamp: "2026-12-18T12:00:00Z", Country: "IT", UUID: "uuid-y1", Action: "remaster", Distro: DistroInfo{ID: "ubuntu"}},
		{Timestamp: "2026-12-18T23:59:59Z", Country: "DE", UUID: "uuid-y2", ParentID: "uuid-y1", Action: "sysinstall", Distro: DistroInfo{ID: "ubuntu"}},
		// Today / Saturday (2026-12-19): 2 events (1 sysinstall on uuid-y1 seen Friday, 1 sysinstall on uuid-t1 new today) -> 1 new machine
		{Timestamp: "2026-12-19T00:05:00Z", Country: "IT", UUID: "uuid-y1", Action: "sysinstall", Distro: DistroInfo{ID: "ubuntu"}},
		{Timestamp: "2026-12-19T14:20:00Z", Country: "IT", UUID: "uuid-t1", ParentID: "uuid-y1", Action: "sysinstall", Distro: DistroInfo{ID: "debian"}},
	}

	indexed := make([]indexedCensusRecord, 0, len(raw))
	for _, r := range raw {
		indexed = append(indexed, newIndexedCensusRecord(r))
	}

	sum := summarizeIndexedRecordsAt(indexed, nil, nil, CensusFilter{}, refNow)
	if len(sum.DailyGrowth) != 8 {
		t.Fatalf("expected 8 daily growth buckets (7 previous days + today), got %d", len(sum.DailyGrowth))
	}

	wantWeekdays := []string{"Saturday", "Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"}
	for i, wantLbl := range wantWeekdays {
		if sum.DailyGrowth[i].Label != wantLbl {
			t.Errorf("bucket %d: expected label %q, got %q", i, wantLbl, sum.DailyGrowth[i].Label)
		}
	}

	d0 := sum.DailyGrowth[0]
	if d0.Label != "Saturday" || d0.Date != "2026-12-12" || d0.Events != 2 || d0.Remasters != 1 || d0.Sysinstalls != 1 || d0.NewMachines != 1 {
		t.Errorf("unexpected previous Saturday bucket (2026-12-12): %+v", d0)
	}

	y := sum.DailyGrowth[6]
	if y.Label != "Friday" || y.Date != "2026-12-18" || y.Events != 3 || y.Remasters != 2 || y.Sysinstalls != 1 || y.NewMachines != 2 {
		t.Errorf("unexpected Friday row: %+v", y)
	}

	td := sum.DailyGrowth[7]
	if td.Label != "Saturday" || td.Date != "2026-12-19" || td.Events != 2 || td.Remasters != 0 || td.Sysinstalls != 2 || td.NewMachines != 1 {
		t.Errorf("unexpected Saturday (today) row: %+v", td)
	}

	// Verify HTML placement: #daily-growth appears right after #weekly-growth and before #top-remasters, rendered as SVG chart
	htmlOut := renderHTMLSummary(sum)
	weeklyIdx := strings.Index(htmlOut, `id="weekly-growth"`)
	dailyIdx := strings.Index(htmlOut, `id="daily-growth"`)
	topRemIdx := strings.Index(htmlOut, `id="top-remasters"`)
	if weeklyIdx == -1 || dailyIdx == -1 || topRemIdx == -1 {
		t.Fatalf("missing section IDs in HTML: weekly=%d daily=%d top-remasters=%d", weeklyIdx, dailyIdx, topRemIdx)
	}
	if !(weeklyIdx < dailyIdx && dailyIdx < topRemIdx) {
		t.Errorf("expected section order weekly-growth (%d) < daily-growth (%d) < top-remasters (%d)", weeklyIdx, dailyIdx, topRemIdx)
	}
	dailyPanel := htmlOut[dailyIdx:topRemIdx]
	if strings.Contains(dailyPanel, "<table>") {
		t.Errorf("expected #daily-growth panel to render SVG chart instead of <table>")
	}
	for _, want := range []string{
		`<svg xmlns="http://www.w3.org/2000/svg" class="daily-chart-svg"`,
		"Saturday (2026-12-12)",
		"Sunday",
		"Monday",
		"Friday (2026-12-18)",
		"Saturday (2026-12-19)",
		"Saturday*",
		"*Saturday in progress (UTC)",
		`id="yesterday"`,
		`id="today"`,
	} {
		if !strings.Contains(htmlOut, want) {
			t.Errorf("expected HTML output to contain %q", want)
		}
	}

	// Verify text/markdown placement: ### Daily appears after ### Weekly and before ### Most installed respin
	txtOut := renderTextSummary(sum)
	txtWeeklyIdx := strings.Index(txtOut, "### Weekly")
	txtDailyIdx := strings.Index(txtOut, "### Daily")
	txtTopRemIdx := strings.Index(txtOut, "### Most installed respin")
	if !(txtWeeklyIdx != -1 && txtWeeklyIdx < txtDailyIdx && txtDailyIdx < txtTopRemIdx) {
		t.Errorf("expected text section order Weekly (%d) < Daily (%d) < Most installed respin (%d)", txtWeeklyIdx, txtDailyIdx, txtTopRemIdx)
	}
	for _, want := range []string{"Saturday (2026-12-12)", "Friday (2026-12-18)", "Saturday (2026-12-19)"} {
		if !strings.Contains(txtOut, want) {
			t.Errorf("expected text output to contain %q", want)
		}
	}

	// Verify query cache invalidates across UTC midnight rollover
	srv := &CensusServer{
		queryCache:    make(map[string]cachedResponse),
		queryCacheTTL: 10 * time.Minute,
		cacheVersion:  1,
	}
	beforeMidnight := time.Date(2026, 12, 18, 23, 58, 0, 0, time.UTC)
	afterMidnight := time.Date(2026, 12, 19, 0, 1, 0, 0, time.UTC)
	srv.putCachedQueryResponse("format=json", cachedResponse{body: []byte("{}"), createdAt: beforeMidnight}, 1)
	if _, ok := srv.getCachedQueryResponse("format=json", beforeMidnight.Add(time.Minute)); !ok {
		t.Errorf("expected cache hit before UTC midnight")
	}
	if _, ok := srv.getCachedQueryResponse("format=json", afterMidnight); ok {
		t.Errorf("expected cache miss after UTC midnight rollover")
	}
}
