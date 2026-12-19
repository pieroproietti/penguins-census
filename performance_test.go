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

func TestInMemoryStoreDiskSyncAndFailureSafety(t *testing.T) {
	tmpDir := t.TempDir()
	dataFile := filepath.Join(tmpDir, "census.jsonl")

	// 1. Seed census.jsonl with a very long JSONL line (~512 KB extra field)
	// to ensure bufio.Scanner handles large lines (>64KB default, up to 2MB) without truncation.
	largePadding := strings.Repeat("x", 512*1024)
	initialLine := fmt.Sprintf(
		`{"timestamp":"2026-12-01T10:00:00Z","country":"IT","uuid":"seed-uuid-1","eggs_version":"26.12.1","action":"remaster","distro":{"id":"debian"},"system":{"arch":"amd64","desktop":"xfce","virt":"kvm","init":"systemd"},"extra_blob":%q}`+"\n",
		largePadding,
	)
	if err := os.WriteFile(dataFile, []byte(initialLine), 0640); err != nil {
		t.Fatalf("failed to write seed census.jsonl: %v", err)
	}

	srv := NewCensusServer(dataFile, "")
	defer srv.Close()
	srv.SetCachedLatestVersion("v26.12.9")

	// Verify startup loaded the >512KB line properly
	req1 := httptest.NewRequest(http.MethodGet, "/api/census?format=json", nil)
	w1 := httptest.NewRecorder()
	srv.ServeHTTP(w1, req1)
	if w1.Code != http.StatusOK {
		t.Fatalf("expected 200 on initial GET, got %d", w1.Code)
	}
	var sum1 CensusSummary
	if err := json.Unmarshal(w1.Body.Bytes(), &sum1); err != nil {
		t.Fatalf("unmarshal initial summary: %v", err)
	}
	if sum1.TotalEvents != 1 || sum1.ByCountry["IT"] != 1 {
		t.Fatalf("expected 1 seeded IT event from large JSONL line, got %+v", sum1)
	}

	// 2. POST new event: must persist on disk AND invalidate cache so immediate GET sees it
	postBody := `{"uuid":"live-uuid-2","eggs_version":"26.12.9","action":"sysinstall","distro":{"id":"arch"},"system":{"arch":"amd64","desktop":"kde","virt":"none","init":"systemd"}}`
	reqPost := httptest.NewRequest(http.MethodPost, "/api/census", strings.NewReader(postBody))
	wPost := httptest.NewRecorder()
	srv.ServeHTTP(wPost, reqPost)
	if wPost.Code != http.StatusOK {
		t.Fatalf("expected 200 on POST, got %d: %s", wPost.Code, wPost.Body.String())
	}

	diskBytes, err := os.ReadFile(dataFile)
	if err != nil {
		t.Fatalf("failed reading census.jsonl after POST: %v", err)
	}
	if !strings.Contains(string(diskBytes), `"uuid":"live-uuid-2"`) {
		t.Fatalf("expected POST record persisted on disk in census.jsonl")
	}

	req2 := httptest.NewRequest(http.MethodGet, "/api/census?format=json", nil)
	w2 := httptest.NewRecorder()
	srv.ServeHTTP(w2, req2)
	var sum2 CensusSummary
	if err := json.Unmarshal(w2.Body.Bytes(), &sum2); err != nil {
		t.Fatalf("unmarshal second summary: %v", err)
	}
	if sum2.TotalEvents != 2 || sum2.ByDistro["arch"] != 1 {
		t.Fatalf("expected immediate visibility of POST on next GET (total=2, arch=1), got %+v", sum2)
	}

	// 3. Failure safety (skip chmod check only if running as root)
	if os.Geteuid() != 0 {
		if err := os.Chmod(dataFile, 0400); err != nil {
			t.Fatalf("chmod 0400 failed: %v", err)
		}
		defer func() { _ = os.Chmod(dataFile, 0640) }()

		failPost := `{"uuid":"must-not-appear-in-ram","eggs_version":"26.12.9","action":"remaster","distro":{"id":"gentoo"},"system":{"arch":"amd64"}}`
		reqFail := httptest.NewRequest(http.MethodPost, "/api/census", strings.NewReader(failPost))
		wFail := httptest.NewRecorder()
		srv.ServeHTTP(wFail, reqFail)
		if wFail.Code != http.StatusInternalServerError {
			t.Fatalf("expected 500 when disk write fails, got %d", wFail.Code)
		}

		// Verify in-memory store was NOT updated when disk write failed
		reqAfterFail := httptest.NewRequest(http.MethodGet, "/api/census?format=json", nil)
		wAfterFail := httptest.NewRecorder()
		srv.ServeHTTP(wAfterFail, reqAfterFail)
		var sumAfterFail CensusSummary
		if err := json.Unmarshal(wAfterFail.Body.Bytes(), &sumAfterFail); err != nil {
			t.Fatalf("unmarshal summary after failed POST: %v", err)
		}
		if sumAfterFail.TotalEvents != 2 || sumAfterFail.ByDistro["gentoo"] != 0 {
			t.Fatalf("in-memory store diverged from disk after failed POST: %+v", sumAfterFail)
		}

		// Restore write permissions and verify subsequent POST succeeds
		if err := os.Chmod(dataFile, 0640); err != nil {
			t.Fatalf("chmod 0640 failed: %v", err)
		}
		okPost := `{"uuid":"live-uuid-3","eggs_version":"26.12.9","action":"remaster","distro":{"id":"fedora"},"system":{"arch":"amd64"}}`
		reqOK := httptest.NewRequest(http.MethodPost, "/api/census", strings.NewReader(okPost))
		wOK := httptest.NewRecorder()
		srv.ServeHTTP(wOK, reqOK)
		if wOK.Code != http.StatusOK {
			t.Fatalf("expected 200 after restoring permissions, got %d", wOK.Code)
		}
	}
}

func TestQueryCacheHeadersNormalizationTTLAndEviction(t *testing.T) {
	tmpDir := t.TempDir()
	dataFile := filepath.Join(tmpDir, "census.jsonl")

	records := []string{
		`{"timestamp":"2026-12-10T10:00:00Z","country":"IT","uuid":"u1","eggs_version":"26.12.9","action":"remaster","distro":{"id":"debian"},"system":{"arch":"amd64","desktop":"xfce","display_server":"x11","virt":"kvm","init":"systemd"}}`,
		`{"timestamp":"2026-12-11T10:00:00Z","country":"DE","uuid":"u2","eggs_version":"26.12.9","action":"sysinstall","distro":{"id":"ubuntu"},"system":{"arch":"amd64","desktop":"gnome","display_server":"wayland","virt":"none","init":"systemd"}}`,
	}
	if err := os.WriteFile(dataFile, []byte(strings.Join(records, "\n")+"\n"), 0640); err != nil {
		t.Fatal(err)
	}

	srv := NewCensusServer(dataFile, "")
	defer srv.Close()
	srv.SetCachedLatestVersion("v26.12.9")

	// 1. Verify collaborative HTTP headers (Cache-Control, ETag, Last-Modified, Vary)
	reqA := httptest.NewRequest(http.MethodGet, "/api/census?virt=kvm&country=IT&distro=debian&format=json", nil)
	wA := httptest.NewRecorder()
	srv.ServeHTTP(wA, reqA)
	if wA.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", wA.Code)
	}
	if cc := wA.Header().Get("Cache-Control"); cc != "public, max-age=300" {
		t.Errorf("expected Cache-Control 'public, max-age=300', got %q", cc)
	}
	etagA := wA.Header().Get("ETag")
	if etagA == "" {
		t.Fatalf("expected non-empty ETag header")
	}
	lastModA := wA.Header().Get("Last-Modified")
	if lastModA == "" {
		t.Fatalf("expected non-empty Last-Modified header")
	}
	if _, err := http.ParseTime(lastModA); err != nil {
		t.Errorf("invalid Last-Modified HTTP time format %q: %v", lastModA, err)
	}
	if vary := wA.Header().Get("Vary"); !strings.Contains(vary, "Accept") {
		t.Errorf("expected Vary header to include Accept, got %q", vary)
	}

	// 2. Equivalent query with shuffled parameters, alias 'virtualization', Accept header, and unknown crawler params
	// must normalize to the exact same cache key (cache size stays 1) and return identical ETag.
	reqB := httptest.NewRequest(http.MethodGet, "/api/census?country=IT&distro=debian&virtualization=kvm&utm_source=crawler&cb=999", nil)
	reqB.Header.Set("Accept", "application/json")
	wB := httptest.NewRecorder()
	srv.ServeHTTP(wB, reqB)
	if wB.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", wB.Code)
	}
	if wB.Header().Get("ETag") != etagA {
		t.Errorf("expected normalized query to hit same cached ETag %s, got %s", etagA, wB.Header().Get("ETag"))
	}
	srv.cacheMu.RLock()
	cacheLen := len(srv.queryCache)
	srv.cacheMu.RUnlock()
	if cacheLen != 1 {
		t.Errorf("expected 1 normalized entry in queryCache, got %d", cacheLen)
	}

	// 3. Conditional GET with If-None-Match -> 304 Not Modified with empty body
	req304 := httptest.NewRequest(http.MethodGet, "/api/census?country=IT&distro=debian&virt=kvm&format=json", nil)
	req304.Header.Set("If-None-Match", etagA)
	w304 := httptest.NewRecorder()
	srv.ServeHTTP(w304, req304)
	if w304.Code != http.StatusNotModified {
		t.Fatalf("expected 304 Not Modified on matching If-None-Match, got %d", w304.Code)
	}
	if w304.Body.Len() != 0 {
		t.Errorf("expected empty body on 304 response, got %d bytes", w304.Body.Len())
	}

	// 4. POST invalidates cache -> old ETag must now return 200 OK with updated ETag
	reqPost := httptest.NewRequest(http.MethodPost, "/api/census", strings.NewReader(
		`{"uuid":"u3","eggs_version":"26.12.9","action":"sysinstall","distro":{"id":"debian"},"system":{"arch":"amd64","desktop":"xfce","virt":"kvm"}}`,
	))
	reqPost.Header.Set("X-Real-IP", "203.0.113.1")
	wPost := httptest.NewRecorder()
	srv.ServeHTTP(wPost, reqPost)
	if wPost.Code != http.StatusOK {
		t.Fatalf("POST failed: %d", wPost.Code)
	}

	// Query unfiltered JSON before/after TTL & capacity eviction test
	reqAll := httptest.NewRequest(http.MethodGet, "/api/census?format=json", nil)
	wAll := httptest.NewRecorder()
	srv.ServeHTTP(wAll, reqAll)
	if wAll.Code != http.StatusOK {
		t.Fatalf("GET after POST failed: %d", wAll.Code)
	}

	// 5. Bounded cache capacity under crawler combinatorial explosion
	for i := 0; i < maxQueryCacheEntries+150; i++ {
		u := fmt.Sprintf("/api/census?country=C%d&distro=d%d&format=json", i%30, i)
		reqCrawl := httptest.NewRequest(http.MethodGet, u, nil)
		wCrawl := httptest.NewRecorder()
		srv.ServeHTTP(wCrawl, reqCrawl)
		if wCrawl.Code != http.StatusOK {
			t.Fatalf("crawler GET %d failed: %d", i, wCrawl.Code)
		}
	}
	srv.cacheMu.RLock()
	boundedLen := len(srv.queryCache)
	srv.cacheMu.RUnlock()
	if boundedLen > maxQueryCacheEntries {
		t.Fatalf("queryCache exceeded maxQueryCacheEntries (%d): got %d", maxQueryCacheEntries, boundedLen)
	}

	// 6. TTL expiration test
	srv.SetQueryCacheTTL(20 * time.Millisecond)
	reqTTL := httptest.NewRequest(http.MethodGet, "/api/census?format=txt", nil)
	wTTL := httptest.NewRecorder()
	srv.ServeHTTP(wTTL, reqTTL)
	if wTTL.Code != http.StatusOK {
		t.Fatalf("GET txt failed: %d", wTTL.Code)
	}
	time.Sleep(30 * time.Millisecond)
	if _, ok := srv.getCachedQueryResponse(buildQueryCacheKey(CensusFilter{}, "txt"), time.Now()); ok {
		t.Errorf("expected cached response to expire after TTL")
	}
}

func generateSyntheticCensusJSONL(n int) []byte {
	countries := []string{"IT", "DE", "US", "FR", "BR", "ES", "JP", "GB", "CA", "PL"}
	distros := []string{"debian", "ubuntu", "arch", "manjaro", "linuxmint", "fedora", "devuan", "alpine"}
	desktops := []string{"xfce", "kde", "gnome", "cinnamon", "mate", ""}
	virts := []string{"none", "kvm", "vmware", "oracle", "qemu"}
	versions := []string{"26.11.26", "26.12.1", "26.12.7", "26.12.9"}
	arches := []string{"amd64", "arm64"}

	var sb strings.Builder
	sb.Grow(n * 260)
	baseTime := time.Date(2026, 10, 22, 8, 0, 0, 0, time.UTC)
	for i := 0; i < n; i++ {
		action := "remaster"
		if i%2 == 1 {
			action = "sysinstall"
		}
		ts := baseTime.Add(time.Duration(i) * 15 * time.Minute).Format(time.RFC3339)
		fmt.Fprintf(&sb,
			`{"timestamp":%q,"country":%q,"uuid":"machine-%04d","eggs_version":%q,"action":%q,"distro":{"id":%q,"codename":"stable","release":"1"},"system":{"arch":%q,"desktop":%q,"display_server":"x11","virt":%q,"init":"systemd"},"options":{"clone":%v,"coexist":false}}`+"\n",
			ts,
			countries[i%len(countries)],
			i%900,
			versions[i%len(versions)],
			action,
			distros[i%len(distros)],
			arches[i%len(arches)],
			desktops[i%len(desktops)],
			virts[i%len(virts)],
			i%5 == 0,
		)
	}
	return []byte(sb.String())
}

func TestConcurrentDiverseGetQueriesZeroDiskIO(t *testing.T) {
	tmpDir := t.TempDir()
	dataFile := filepath.Join(tmpDir, "census.jsonl")

	const totalRecords = 2500
	if err := os.WriteFile(dataFile, generateSyntheticCensusJSONL(totalRecords), 0640); err != nil {
		t.Fatalf("write synthetic census.jsonl: %v", err)
	}

	srv := NewCensusServer(dataFile, "")
	defer srv.Close()
	srv.SetCachedLatestVersion("v26.12.9")

	// Remove census.jsonl from disk AFTER server startup:
	// this proves 100% that concurrent GET /api/census requests with brand-new
	// query string combinations perform ZERO disk reads on census.jsonl!
	if err := os.Remove(dataFile); err != nil {
		t.Fatalf("failed to remove dataFile after startup: %v", err)
	}

	countries := []string{"IT", "DE", "US", "FR", "BR", "ES", "JP", "GB", ""}
	distros := []string{"debian", "ubuntu", "arch", "manjaro", "fedora", ""}
	desktops := []string{"xfce", "kde", "gnome", "headless/cli", ""}
	virts := []string{"bare-metal", "kvm", "vmware", ""}
	formats := []string{"json", "txt", "html"}

	const workers = 40
	const reqsPerWorker = 10
	var wg sync.WaitGroup
	wg.Add(workers)

	start := time.Now()
	for wID := 0; wID < workers; wID++ {
		go func(id int) {
			defer wg.Done()
			for j := 0; j < reqsPerWorker; j++ {
				n := id*reqsPerWorker + j
				u := fmt.Sprintf("/api/census?country=%s&distro=%s&desktop=%s&virt=%s&format=%s",
					countries[n%len(countries)],
					distros[(n/3)%len(distros)],
					desktops[(n/7)%len(desktops)],
					virts[(n/11)%len(virts)],
					formats[n%len(formats)],
				)
				req := httptest.NewRequest(http.MethodGet, u, nil)
				rec := httptest.NewRecorder()
				srv.ServeHTTP(rec, req)
				if rec.Code != http.StatusOK {
					t.Errorf("GET %s returned status %d", u, rec.Code)
					return
				}
				if rec.Header().Get("Cache-Control") != "public, max-age=300" {
					t.Errorf("missing Cache-Control on %s", u)
					return
				}
				if rec.Body.Len() == 0 {
					t.Errorf("empty response body on %s", u)
					return
				}
			}
		}(wID)
	}
	wg.Wait()
	elapsed := time.Since(start)

	// Verify unfiltered count from memory is still exact (2500)
	reqAll := httptest.NewRequest(http.MethodGet, "/api/census?format=json", nil)
	wAll := httptest.NewRecorder()
	srv.ServeHTTP(wAll, reqAll)
	var sum CensusSummary
	if err := json.Unmarshal(wAll.Body.Bytes(), &sum); err != nil {
		t.Fatalf("decode unfiltered summary: %v", err)
	}
	if sum.TotalEvents != totalRecords {
		t.Fatalf("expected %d events in memory without disk file, got %d", totalRecords, sum.TotalEvents)
	}
	t.Logf("Served %d concurrent diverse GET queries across %d records with ZERO disk I/O in %s",
		workers*reqsPerWorker, totalRecords, elapsed)
}

func TestConcurrentMixedReadsAndWritesConsistency(t *testing.T) {
	tmpDir := t.TempDir()
	dataFile := filepath.Join(tmpDir, "census.jsonl")

	const initialRecords = 200
	if err := os.WriteFile(dataFile, generateSyntheticCensusJSONL(initialRecords), 0640); err != nil {
		t.Fatal(err)
	}

	srv := NewCensusServer(dataFile, "")
	defer srv.Close()
	srv.SetCachedLatestVersion("v26.12.9")

	const writers = 15
	const readers = 30
	var wg sync.WaitGroup
	wg.Add(writers + readers)

	for i := 0; i < writers; i++ {
		go func(id int) {
			defer wg.Done()
			payload := fmt.Sprintf(`{"uuid":"writer-%d","eggs_version":"26.12.9","action":"remaster","distro":{"id":"debian"},"system":{"arch":"amd64","desktop":"xfce"}}`, id)
			req := httptest.NewRequest(http.MethodPost, "/api/census", strings.NewReader(payload))
			w := httptest.NewRecorder()
			srv.ServeHTTP(w, req)
			if w.Code != http.StatusOK {
				t.Errorf("concurrent POST %d failed: %d", id, w.Code)
			}
		}(i)
	}

	for i := 0; i < readers; i++ {
		go func(id int) {
			defer wg.Done()
			formats := []string{"json", "txt", "html"}
			distros := []string{"debian", "ubuntu", "arch", ""}
			for k := 0; k < 5; k++ {
				u := fmt.Sprintf("/api/census?distro=%s&format=%s", distros[(id+k)%len(distros)], formats[(id+k)%len(formats)])
				req := httptest.NewRequest(http.MethodGet, u, nil)
				w := httptest.NewRecorder()
				srv.ServeHTTP(w, req)
				if w.Code != http.StatusOK {
					t.Errorf("concurrent GET %s failed: %d", u, w.Code)
				}
			}
		}(i)
	}

	wg.Wait()

	// Verify disk line count matches in-memory GET TotalEvents
	rawBytes, err := os.ReadFile(dataFile)
	if err != nil {
		t.Fatalf("read census.jsonl: %v", err)
	}
	diskLines := strings.Split(strings.TrimSpace(string(rawBytes)), "\n")
	wantTotal := initialRecords + writers
	if len(diskLines) != wantTotal {
		t.Fatalf("expected %d lines on disk, got %d", wantTotal, len(diskLines))
	}

	reqCheck := httptest.NewRequest(http.MethodGet, "/api/census?format=json", nil)
	wCheck := httptest.NewRecorder()
	srv.ServeHTTP(wCheck, reqCheck)
	var sum CensusSummary
	if err := json.Unmarshal(wCheck.Body.Bytes(), &sum); err != nil {
		t.Fatalf("unmarshal check summary: %v", err)
	}
	if sum.TotalEvents != wantTotal {
		t.Fatalf("expected in-memory TotalEvents=%d matching disk, got %d", wantTotal, sum.TotalEvents)
	}
}

func BenchmarkConcurrentDiverseGetQueries(b *testing.B) {
	tmpDir := b.TempDir()
	dataFile := filepath.Join(tmpDir, "census.jsonl")

	// Use a copy of real reference census.jsonl (~2.4 MB) if available, otherwise synthetic 8,500 records (~2.4 MB)
	if refData, err := os.ReadFile("census.jsonl"); err == nil && len(refData) > 0 {
		if writeErr := os.WriteFile(dataFile, refData, 0640); writeErr != nil {
			b.Fatal(writeErr)
		}
	} else {
		if writeErr := os.WriteFile(dataFile, generateSyntheticCensusJSONL(8500), 0640); writeErr != nil {
			b.Fatal(writeErr)
		}
	}

	srv := NewCensusServer(dataFile, "")
	defer srv.Close()
	srv.SetCachedLatestVersion("v26.12.9")

	queries := make([]string, 240)
	countries := []string{"IT", "DE", "US", "FR", "BR", "ES", "JP", "GB", ""}
	distros := []string{"debian", "ubuntu", "arch", "manjaro", "linuxmint", ""}
	desktops := []string{"xfce", "kde", "gnome", "headless/cli", ""}
	formats := []string{"html", "json", "txt"}
	for i := range queries {
		queries[i] = fmt.Sprintf("/api/census?country=%s&distro=%s&desktop=%s&format=%s",
			countries[i%len(countries)],
			distros[(i/3)%len(distros)],
			desktops[(i/7)%len(desktops)],
			formats[i%len(formats)],
		)
	}

	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		idx := 0
		for pb.Next() {
			u := queries[idx%len(queries)]
			idx++
			req := httptest.NewRequest(http.MethodGet, u, nil)
			w := httptest.NewRecorder()
			srv.ServeHTTP(w, req)
			if w.Code != http.StatusOK {
				b.Fatalf("unexpected status %d", w.Code)
			}
		}
	})
}

func BenchmarkUncachedUniqueGetQueries(b *testing.B) {
	tmpDir := b.TempDir()
	dataFile := filepath.Join(tmpDir, "census.jsonl")

	if refData, err := os.ReadFile("census.jsonl"); err == nil && len(refData) > 0 {
		if writeErr := os.WriteFile(dataFile, refData, 0640); writeErr != nil {
			b.Fatal(writeErr)
		}
	} else {
		if writeErr := os.WriteFile(dataFile, generateSyntheticCensusJSONL(8500), 0640); writeErr != nil {
			b.Fatal(writeErr)
		}
	}

	srv := NewCensusServer(dataFile, "")
	defer srv.Close()
	srv.SetCachedLatestVersion("v26.12.9")

	countries := []string{"IT", "DE", "US", "FR", "BR", "ES", "JP", "GB"}
	distros := []string{"debian", "ubuntu", "arch", "manjaro", "linuxmint", "fedora"}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		u := fmt.Sprintf("/api/census?country=%s&distro=%s&version=uncached-%d&format=html",
			countries[i%len(countries)],
			distros[i%len(distros)],
			i,
		)
		req := httptest.NewRequest(http.MethodGet, u, nil)
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			b.Fatalf("unexpected status %d", w.Code)
		}
	}
}
