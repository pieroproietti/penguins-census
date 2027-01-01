package main

import (
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCensusFormatsAndFallbacks(t *testing.T) {
	tmpDir := t.TempDir()
	srv := NewCensusServer(filepath.Join(tmpDir, "census.jsonl"), "")
	defer srv.Close()

	// Post event with empty desktop and empty virt to verify fallback defaults
	events := []string{
		`{"uuid":"u1","eggs_version":"10.1.0","action":"remaster","distro":{"id":"debian"},"system":{"arch":"amd64","desktop":"","display_server":"","virt":"","init":"systemd"},"options":{"clone":true,"compression":"zstd","coexist":false}}`,
		`{"uuid":"u2","eggs_version":"10.1.0","action":"remaster","distro":{"id":"debian"},"system":{"arch":"amd64","desktop":"kde","display_server":"x11","virt":"kvm","init":"systemd"},"options":{"clone":false,"compression":"xz","coexist":true}}`,
		`{"uuid":"u3","eggs_version":"10.0.9","action":"sysinstall","distro":{"id":"ubuntu"},"system":{"arch":"arm64","desktop":"kde","display_server":"wayland","virt":"","init":"openrc"},"options":{"clone":false,"compression":"zstd","coexist":false}}`,
	}
	for _, ev := range events {
		req := httptest.NewRequest(http.MethodPost, "/api/census", strings.NewReader(ev))
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("POST failed: %d", w.Code)
		}
	}

	// 1. ?format=json
	reqJSON := httptest.NewRequest(http.MethodGet, "/api/census?format=json", nil)
	wJSON := httptest.NewRecorder()
	srv.ServeHTTP(wJSON, reqJSON)
	if wJSON.Code != http.StatusOK {
		t.Fatalf("expected 200 for ?format=json, got %d", wJSON.Code)
	}
	var sum CensusSummary
	if err := json.Unmarshal(wJSON.Body.Bytes(), &sum); err != nil {
		t.Fatalf("failed to decode ?format=json: %v", err)
	}
	if sum.ByDesktop["headless/cli"] != 1 || sum.ByDesktop["kde"] != 2 {
		t.Errorf("expected headless/cli=1 and kde=2, got %+v", sum.ByDesktop)
	}
	if sum.ByDisplayServer["headless/cli"] != 1 || sum.ByDisplayServer["x11"] != 1 || sum.ByDisplayServer["wayland"] != 1 {
		t.Errorf("expected headless/cli=1, x11=1, wayland=1, got %+v", sum.ByDisplayServer)
	}
	if sum.ByVirt["bare-metal"] != 2 || sum.ByVirt["kvm"] != 1 {
		t.Errorf("expected bare-metal=2 and kvm=1, got %+v", sum.ByVirt)
	}

	// 2. ?format=txt and User-Agent: curl/8.5.0
	for _, tc := range []struct {
		name string
		url  string
		ua   string
	}{
		{name: "query format=txt", url: "/api/census?format=txt", ua: "Mozilla/5.0"},
		{name: "curl user-agent", url: "/api/census", ua: "curl/8.5.0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reqTxt := httptest.NewRequest(http.MethodGet, tc.url, nil)
			if tc.ua != "" {
				reqTxt.Header.Set("User-Agent", tc.ua)
			}
			wTxt := httptest.NewRecorder()
			srv.ServeHTTP(wTxt, reqTxt)
			if wTxt.Code != http.StatusOK {
				t.Fatalf("expected 200, got %d", wTxt.Code)
			}
			ct := wTxt.Header().Get("Content-Type")
			if !strings.HasPrefix(ct, "text/plain") {
				t.Errorf("expected text/plain Content-Type, got %q", ct)
			}
			body := wTxt.Body.String()
			for _, expected := range []string{
				"Total Events:        3",
				"Unique Machines:     3",
				"Remasters/Clones:    2/1",
				"Sysinstalls/Clones:  1/0",
				"### Country",
				"### Distro",
				"### Desktop",
				"### Display Server",
				"### Init",
				"### Virt",
				"### Arch",
				"headless/cli",
				"bare-metal",
			} {
				if !strings.Contains(body, expected) {
					t.Errorf("expected text report to contain %q, got:\n%s", expected, body)
				}
			}
			if strings.Contains(body, "### Version") {
				t.Errorf("expected text report to not contain Version table, got:\n%s", body)
			}
			if strings.Contains(body, "### Action") {
				t.Errorf("expected text report to not contain Action table, got:\n%s", body)
			}
			if strings.Contains(body, "Compression") {
				t.Errorf("expected text report to not contain Compression table, got:\n%s", body)
			}
			// Verify ranking in Distro table: debian (2) appears before ubuntu (1)
			idxDistroSection := strings.Index(body, "### Distro")
			if idxDistroSection == -1 {
				t.Fatalf("expected ### Distro section in text report")
			}
			distroSection := body[idxDistroSection:]
			idxDebian := strings.Index(distroSection, "debian")
			idxUbuntu := strings.Index(distroSection, "ubuntu")
			if idxDebian == -1 || idxUbuntu == -1 || idxDebian > idxUbuntu {
				t.Errorf("expected debian (count 2) to be ranked before ubuntu (count 1) in Distro table")
			}
		})
	}

	// 3. ?format=html and Accept: text/html
	for _, tc := range []struct {
		name   string
		url    string
		accept string
	}{
		{name: "query format=html", url: "/api/census?format=html", accept: ""},
		{name: "browser Accept text/html", url: "/api/census", accept: "text/html,application/xhtml+xml"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reqHTML := httptest.NewRequest(http.MethodGet, tc.url, nil)
			if tc.accept != "" {
				reqHTML.Header.Set("Accept", tc.accept)
			}
			wHTML := httptest.NewRecorder()
			srv.ServeHTTP(wHTML, reqHTML)
			if wHTML.Code != http.StatusOK {
				t.Fatalf("expected 200, got %d", wHTML.Code)
			}
			ct := wHTML.Header().Get("Content-Type")
			if !strings.HasPrefix(ct, "text/html") {
				t.Errorf("expected text/html Content-Type, got %q", ct)
			}
			body := wHTML.Body.String()
			for _, expected := range []string{
				"<!DOCTYPE html>",
				"penguins' eggs",
				`href="https://penguins-eggs.net/"`,
				"Census, since 22 October 2026",
				"Total Events",
				"Unique Machines",
				"Remasters",
				"Sysinstalls",
				"Remasters/Clones",
				"Sysinstalls/Clones",
				"Recent Sysinstalls",
				"id=\"recent-sysinstalls\"",
				"Recent Remasters",
				"id=\"recent-remasters\"",
				"headless/cli",
				"bare-metal",
			} {
				if !strings.Contains(body, expected) {
					t.Errorf("expected HTML dashboard to contain %q", expected)
				}
			}
			if strings.Contains(body, ">Home</a>") {
				t.Errorf("expected HTML dashboard to not display Home button")
			}
			if strings.Contains(body, "ai-report") {
				t.Errorf("expected HTML dashboard to not contain ai-report section")
			}
			if strings.Contains(body, "Coexist") {
				t.Errorf("expected HTML dashboard to not display Coexist")
			}
			if strings.Contains(body, "Compression") {
				t.Errorf("expected HTML dashboard to not display Compression")
			}

			if strings.Contains(body, `id="action"`) {
				t.Errorf("expected HTML dashboard to not display Action table")
			}
			if strings.Contains(body, `id="version"`) || strings.Contains(body, `id="eggs-version"`) {
				t.Errorf("expected HTML dashboard to not display Version table")
			}
			if strings.Contains(body, `id="unique-ips"`) || strings.Contains(body, "Unique IPs") {
				t.Errorf("expected HTML dashboard to not display Unique IPs section")
			}

			// Verify recent-remasters appears before recent-sysinstalls
			remIdx := strings.Index(body, `id="recent-remasters"`)
			sysIdx := strings.Index(body, `id="recent-sysinstalls"`)
			if remIdx == -1 || sysIdx == -1 || remIdx >= sysIdx {
				t.Errorf("expected id=\"recent-remasters\" (pos %d) to appear before id=\"recent-sysinstalls\" (pos %d)", remIdx, sysIdx)
			}

			// Verify section and table order: arch (directly under world-map, before overview), then country, distro, desktop, display-server, init-system, virtualization
			headers := []string{
				`id="arch"`,
				`id="overview"`,
				`id="country"`,
				`id="distro"`,
				`id="desktop"`,
				`id="display-server"`,
				`id="init-system"`,
				`id="virtualization"`,
			}
			lastIdx := -1
			for _, h := range headers {
				idx := strings.Index(body, h)
				if idx == -1 {
					t.Errorf("expected section anchor %s in HTML dashboard", h)
				} else if idx <= lastIdx {
					t.Errorf("expected anchor %s (pos %d) to appear after previous anchor (pos %d)", h, idx, lastIdx)
				}
				lastIdx = idx
			}

			// Verify card anchors and table aliases
			for _, expectedAnchor := range []string{
				`id="overview"`,
				`id="total-events"`,
				`id="unique-machines"`,
				`id="remasters"`,
				`id="remaster"`,
				`id="installations"`,
				`id="sysinstall"`,
				`id="clones"`,
				`id="clone"`,
				`id="display_server"`,
				`id="virt"`,
				`id="init"`,
				`href="#country"`,
				`href="#distro"`,
				`href="#desktop"`,
				`href="#display-server"`,
			} {
				if !strings.Contains(body, expectedAnchor) {
					t.Errorf("expected HTML dashboard to contain anchor %q", expectedAnchor)
				}
			}
		})
	}
}

func TestCommunityXSSAndURLSanitization(t *testing.T) {
	tmpDir := t.TempDir()
	dataFile := filepath.Join(tmpDir, "census.jsonl")
	commDir := filepath.Join(tmpDir, "community")

	srv := NewCensusServer(dataFile, "")
	srv.SetCommunityDir(commDir)

	authorID := "55555555-5555-5555-5555-555555555555"
	srv.gravatarClient.SetCached(authorID, "<script>alert('xss-nick')</script>")

	payload := `{
		"author_id": "` + authorID + `",
		"uuid": "machine-555",
		"enabled": true
	}`

	req := httptest.NewRequest(http.MethodPost, "/api/community", strings.NewReader(payload))
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	if w.Code != http.StatusOK && w.Code != http.StatusCreated {
		t.Fatalf("failed to save profile: %s", w.Body.String())
	}

	// Request HTML
	reqHTML := httptest.NewRequest(http.MethodGet, "/api/community?format=html", nil)
	wHTML := httptest.NewRecorder()
	srv.ServeHTTP(wHTML, reqHTML)
	if wHTML.Code != http.StatusOK {
		t.Fatalf("expected 200 on HTML, got %d", wHTML.Code)
	}

	htmlBody := wHTML.Body.String()

	// Verify unescaped scripts / tags are NOT present
	if strings.Contains(htmlBody, "<script>alert('xss-nick')</script>") {
		t.Errorf("raw unescaped script tag found in HTML")
	}

	// Verify properly escaped HTML entities ARE present
	if !strings.Contains(htmlBody, "&lt;script&gt;alert(&#39;xss-nick&#39;)&lt;/script&gt;") && !strings.Contains(htmlBody, "&lt;script&gt;alert('xss-nick')&lt;/script&gt;") {
		t.Errorf("escaped script was not found as expected in %s", htmlBody)
	}

	// Verify javascript: or data: was NEVER put in href attribute
	if strings.Contains(htmlBody, `href="javascript:`) || strings.Contains(htmlBody, `href='javascript:`) {
		t.Errorf("unsafe javascript: URI found in href attribute!")
	}
	if strings.Contains(htmlBody, `href="data:`) || strings.Contains(htmlBody, `href='data:`) {
		t.Errorf("unsafe data: URI found in href attribute!")
	}
}

func TestCountryToFlag(t *testing.T) {
	tests := []struct {
		code string
		want string
	}{
		{"IT", "🇮🇹"},
		{"it", "🇮🇹"},
		{"US", "🇺🇸"},
		{"DE", "🇩🇪"},
		{"XX", ""},
		{"", ""},
		{"INVALID", ""},
	}
	for _, tc := range tests {
		got := countryToFlag(tc.code)
		if got != tc.want {
			t.Errorf("countryToFlag(%q) = %q, want %q", tc.code, got, tc.want)
		}
	}
}

func TestFormatDistroBadge(t *testing.T) {
	d := DistroInfo{ID: "debian", Codename: "trixie", Release: "13"}
	s := SystemInfo{Arch: "amd64", Desktop: "xfce"}
	badge := formatDistroBadge(d, s)
	expected := "debian trixie (13) • amd64 • xfce"
	if badge != expected {
		t.Errorf("expected badge %q, got %q", expected, badge)
	}

	// Empty defaults
	badgeEmpty := formatDistroBadge(DistroInfo{}, SystemInfo{})
	if !strings.Contains(badgeEmpty, "linux") || !strings.Contains(badgeEmpty, "headless/cli") {
		t.Errorf("expected fallback badge, got %q", badgeEmpty)
	}
}

func TestBuildSocialLinks(t *testing.T) {
	socials := map[string]string{
		"github":   "johndoe",
		"mastodon": "@john@fosstodon.org",
		"telegram": "@johndoe",
		"unsafe":   "javascript:alert(1)",
	}
	links := buildSocialLinks(socials, "https://example.org/contact")
	foundGH := false
	foundTG := false
	foundContact := false
	for _, l := range links {
		if l.Platform == "github" && l.URL == "https://github.com/johndoe" {
			foundGH = true
		}
		if l.Platform == "telegram" && l.URL == "https://t.me/johndoe" {
			foundTG = true
		}
		if l.Platform == "contact" && l.URL == "https://example.org/contact" {
			foundContact = true
		}
		if strings.Contains(l.URL, "javascript:") {
			t.Errorf("unsafe URL included: %+v", l)
		}
	}
	if !foundGH || !foundTG || !foundContact {
		t.Errorf("missing expected social links: %+v", links)
	}
}

func TestPluralRemasters(t *testing.T) {
	if pluralRemasters(1) != "build" {
		t.Errorf("expected build for count 1, got %s", pluralRemasters(1))
	}
	if pluralRemasters(0) != "builds" || pluralRemasters(2) != "builds" {
		t.Errorf("expected builds for count 0 or 2")
	}
}

func TestSortedRows(t *testing.T) {
	m := map[string]int{
		"apple":  10,
		"banana": 30,
		"cherry": 20,
	}
	rows := sortedRows(m, 60)
	if len(rows) != 3 {
		t.Fatalf("expected 3 rows, got %d", len(rows))
	}
	if rows[0].Key != "banana" || rows[0].Count != 30 {
		t.Errorf("expected first row banana/30, got %+v", rows[0])
	}
	if rows[1].Key != "cherry" || rows[1].Count != 20 {
		t.Errorf("expected second row cherry/20, got %+v", rows[1])
	}
	if rows[2].Key != "apple" || rows[2].Count != 10 {
		t.Errorf("expected third row apple/10, got %+v", rows[2])
	}
}

func TestSortedVersionRows(t *testing.T) {
	m := map[string]int{
		"10.0.9":   50,
		"10.0.50":  100,
		"26.10.22": 5,
		"26.10.9":  20,
		"10.1.0":   10,
	}
	rows := sortedVersionRows(m, 185)
	expectedOrder := []string{"26.10.22", "26.10.9", "10.1.0", "10.0.50", "10.0.9"}
	if len(rows) != len(expectedOrder) {
		t.Fatalf("expected %d rows, got %d", len(expectedOrder), len(rows))
	}
	for i, want := range expectedOrder {
		if rows[i].Key != want {
			t.Errorf("row[%d].Key = %q, want %q", i, rows[i].Key, want)
		}
	}
}

func TestRenderViewsEmptySummary(t *testing.T) {
	s := CensusSummary{
		TotalEvents:    0,
		UniqueMachines: 0,
		ByAction:       map[string]int{},
		ByDistro:       map[string]int{},
	}
	txt := renderTextSummary(s)
	if !strings.Contains(txt, "# Penguins Eggs Census Report") {
		t.Errorf("expected header in empty txt summary")
	}

	html := renderHTMLSummary(s)
	if !strings.Contains(html, "<!DOCTYPE html>") || !strings.Contains(html, "penguins' eggs") {
		t.Errorf("expected html header in empty html summary")
	}

	commTxt := renderCommunityText(nil)
	if !strings.Contains(commTxt, "Total Authors:") || !strings.Contains(commTxt, "0") {
		t.Errorf("expected 0 authors in community text")
	}

	commHTML := renderCommunityHTML(nil)
	if !strings.Contains(commHTML, "No community authors registered yet") {
		t.Errorf("expected empty message in community html")
	}
}

func TestRenderArtisanStatsAndCatalog(t *testing.T) {
	artisans := []ArtisanProfile{
		{
			AuthorID:      "distro-artisan",
			DisplayName:   "masterbuilder",
			AvatarURL:     "https://www.gravatar.com/avatar/distro-artisan?s=96&d=identicon",
			ProfileURL:    "https://gravatar.com/distro-artisan",
			Country:       "IT",
			MachinesCount: 3,
			RemasterCount: 5,
			InstallsCount: 12,
			LiveDistros: []ArtisanLiveSummary{
				{
					DistroName: "debian",
					Version:    "13",
					Desktop:    "xfce",
					Arch:       "amd64",
					Count:      3,
					LastSeen:   "2026-10-24T10:00:00Z",
				},
				{
					DistroName: "ubuntu",
					Version:    "24.04",
					Desktop:    "gnome",
					Arch:       "arm64",
					Count:      2,
					LastSeen:   "2026-10-24T11:00:00Z",
				},
			},
			LatestRemaster: &ArtisanRemasterInfo{
				Distro:         DistroInfo{ID: "debian", Release: "13"},
				System:         SystemInfo{Arch: "amd64", Desktop: "xfce"},
				Country:        "IT",
				LastRemasterAt: "2026-10-24T10:00:00Z",
				Count:          5,
			},
		},
	}

	// 1. Test HTML rendering
	html := renderCommunityHTML(artisans)
	for _, expected := range []string{
		"masterbuilder",
		"https://gravatar.com/distro-artisan",
		"5 builds",
		"12 derived installs",
		"Live Distros Catalog:",
		"debian 13 • amd64 • xfce",
		"ubuntu 24.04 • arm64 • gnome",
	} {
		if !strings.Contains(html, expected) {
			t.Errorf("expected community HTML to contain %q", expected)
		}
	}

	// 2. Test Text rendering
	txt := renderCommunityText(artisans)
	for _, expected := range []string{
		"Machines",
		"Remasters",
		"Installs",
		"Gravatar Profile",
		"@masterbuilder",
		"https://gravatar.com/distro-artisan",
		"3",
		"5",
		"12",
		"Live Distro Catalogs",
		"debian 13 • amd64 • xfce: 3 builds",
		"ubuntu 24.04 • arm64 • gnome: 2 builds",
	} {
		if !strings.Contains(txt, expected) {
			t.Errorf("expected community text to contain %q", expected)
		}
	}

	// 3. Test HTML Summary rendering
	sum := CensusSummary{
		TotalEvents:    10,
		UniqueMachines: 5,
		Artisans:       artisans,
		RecentRemasters: []RecentEvent{
			{
				Date:            "2026-10-24T10:00:00Z",
				Country:         "IT",
				Distro:          "debian",
				Desktop:         "xfce",
				DisplayServer:   "x11",
				EggsVersion:     "10.1.0",
				Remaster:        true,
				ArtisanNickname: "masterbuilder",
				ArtisanURL:      "https://example.com/builder",
			},
		},
		ByAction: map[string]int{"remaster": 5, "sysinstall": 12},
		ByDistro: map[string]int{"debian": 10},
	}
	sumHTML := renderHTMLSummary(sum)
	if !strings.Contains(sumHTML, "@masterbuilder") {
		t.Errorf("expected HTML summary recent remasters to contain artisan nickname @masterbuilder")
	}
	if strings.Contains(sumHTML, `id="top-sysinstalls"`) {
		t.Errorf("expected HTML summary to not contain top-sysinstalls table")
	}
	if strings.Contains(sumHTML, `id="community-artisans"`) {
		t.Errorf("expected HTML summary to not contain community-artisans table")
	}
}

func TestFormatTimeAgo(t *testing.T) {
	now := time.Now().UTC()
	if got := formatTimeAgo(""); got != "-" {
		t.Errorf("expected '-' for empty string, got %q", got)
	}
	if got := formatTimeAgo(now.Format(time.RFC3339)); got != "just now" {
		t.Errorf("expected 'just now', got %q", got)
	}
	if got := formatTimeAgo(now.Add(-30 * time.Second).Format("2006-01-02 15:04:05")); !strings.HasSuffix(got, "s ago") {
		t.Errorf("expected seconds ago, got %q", got)
	}
	if got := formatTimeAgo(now.Add(-5 * time.Minute).Format("2006-01-02 15:04:05")); got != "5m ago" {
		t.Errorf("expected '5m ago', got %q", got)
	}
	if got := formatTimeAgo(now.Add(-3 * time.Hour).Format("2006-01-02 15:04:05")); got != "3h ago" {
		t.Errorf("expected '3h ago', got %q", got)
	}
	if got := formatTimeAgo(now.Add(-48 * time.Hour).Format("2006-01-02 15:04:05")); got != "2d ago" {
		t.Errorf("expected '2d ago', got %q", got)
	}
}

func TestInteractiveCensusFiltering(t *testing.T) {
	tmpDir := t.TempDir()
	dataFile := filepath.Join(tmpDir, "census.jsonl")

	records := []string{
		`{"timestamp":"2026-12-10T10:00:00Z","country":"IT","uuid":"m-it-1","eggs_version":"26.12.1","action":"remaster","distro":{"id":"debian"},"system":{"arch":"amd64","desktop":"xfce","display_server":"x11","virt":"kvm","init":"systemd"},"options":{"clone":true}}`,
		`{"timestamp":"2026-12-11T10:00:00Z","country":"IT","uuid":"m-it-2","eggs_version":"26.12.9","action":"sysinstall","distro":{"id":"ubuntu"},"system":{"arch":"amd64","desktop":"","display_server":"","virt":"none","init":"systemd"}}`,
		`{"timestamp":"2026-12-12T10:00:00Z","country":"DE","uuid":"m-de-1","eggs_version":"26.12.9","action":"remaster","distro":{"id":"arch"},"system":{"arch":"amd64","desktop":"kde","display_server":"wayland","virt":"kvm","init":"systemd"}}`,
		`{"timestamp":"2026-12-13T10:00:00Z","country":"US","uuid":"m-us-1","eggs_version":"26.11.26","action":"sysinstall","distro":{"id":"debian"},"system":{"arch":"arm64","desktop":"xfce","display_server":"x11","virt":"qemu","init":"openrc"}}`,
	}
	if err := os.WriteFile(dataFile, []byte(strings.Join(records, "\n")+"\n"), 0644); err != nil {
		t.Fatal(err)
	}

	srv := NewCensusServer(dataFile, "")
	defer srv.Close()
	srv.SetCachedLatestVersion("v26.12.9")

	// 1. Unfiltered HTML should have clickable links for Country, Distro, Desktop, Display Server, Version and no active filter bar
	reqAll := httptest.NewRequest(http.MethodGet, "/api/census?format=html", nil)
	wAll := httptest.NewRecorder()
	srv.ServeHTTP(wAll, reqAll)
	if wAll.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", wAll.Code)
	}
	allHTML := wAll.Body.String()
	if strings.Contains(allHTML, `id="active-filters"`) {
		t.Errorf("expected no active-filters bar when unfiltered")
	}
	for _, link := range []string{
		`href="?country=IT"`,
		`href="?distro=debian"`,
		`href="?desktop=xfce"`,
		`href="?display_server=x11"`,
		`href="?version=26.12.9"`,
		`href="?desktop=headless%2Fcli"`,
	} {
		if !strings.Contains(allHTML, link) {
			t.Errorf("expected unfiltered HTML to contain clickable filter link %s", link)
		}
	}

	// 2. Filter by Country=IT in HTML: verify drill-down links, active chip, and filtered counts
	reqIT := httptest.NewRequest(http.MethodGet, "/api/census?country=IT&format=html", nil)
	wIT := httptest.NewRecorder()
	srv.ServeHTTP(wIT, reqIT)
	itHTML := wIT.Body.String()
	for _, expected := range []string{
		`id="active-filters"`,
		`Country: <strong>IT</strong>`,
		`Reset filters`,
		`href="?country=IT&amp;distro=debian"`,
	} {
		if !strings.Contains(itHTML, expected) {
			t.Errorf("expected filtered IT HTML to contain %q, got:\n%s", expected, itHTML)
		}
	}
	if strings.Contains(itHTML, `>arch<`) || strings.Contains(itHTML, `>DE<`) {
		t.Errorf("expected non-IT records (DE/arch) to be excluded from IT HTML view")
	}

	// 3. Combined filters: country=IT & desktop=headless/cli in JSON
	reqComboJSON := httptest.NewRequest(http.MethodGet, "/api/census?country=it&desktop=headless%2Fcli&format=json", nil)
	wComboJSON := httptest.NewRecorder()
	srv.ServeHTTP(wComboJSON, reqComboJSON)
	var comboSum CensusSummary
	if err := json.Unmarshal(wComboJSON.Body.Bytes(), &comboSum); err != nil {
		t.Fatalf("failed to decode JSON: %v", err)
	}
	if comboSum.TotalEvents != 1 || comboSum.UniqueMachines != 1 {
		t.Errorf("expected 1 event and 1 machine for IT+headless/cli, got events=%d machines=%d", comboSum.TotalEvents, comboSum.UniqueMachines)
	}
	if comboSum.ByDistro["ubuntu"] != 1 || len(comboSum.ByDistro) != 1 {
		t.Errorf("expected only ubuntu=1 in ByDistro, got %+v", comboSum.ByDistro)
	}
	if comboSum.Filters == nil || comboSum.Filters.Country != "it" || comboSum.Filters.Desktop != "headless/cli" {
		t.Errorf("unexpected Filters in JSON summary: %+v", comboSum.Filters)
	}

	// 4. Filter by Version=26.12.9 in plain text / markdown
	reqVerTxt := httptest.NewRequest(http.MethodGet, "/api/census?version=26.12.9&format=txt", nil)
	wVerTxt := httptest.NewRecorder()
	srv.ServeHTTP(wVerTxt, reqVerTxt)
	verTxt := wVerTxt.Body.String()
	for _, expected := range []string{
		"- Active Filters:      version=26.12.9",
		"- Total Events:        2",
		"- Unique Machines:     2",
	} {
		if !strings.Contains(verTxt, expected) {
			t.Errorf("expected filtered text summary to contain %q, got:\n%s", expected, verTxt)
		}
	}

	// 5. Filter by Display Server = wayland
	reqDS := httptest.NewRequest(http.MethodGet, "/api/census?display_server=wayland&format=json", nil)
	wDS := httptest.NewRecorder()
	srv.ServeHTTP(wDS, reqDS)
	var dsSum CensusSummary
	if err := json.Unmarshal(wDS.Body.Bytes(), &dsSum); err != nil {
		t.Fatalf("failed to decode JSON: %v", err)
	}
	if dsSum.TotalEvents != 1 || dsSum.ByCountry["DE"] != 1 {
		t.Errorf("expected 1 DE event for display_server=wayland, got %+v", dsSum)
	}
}

func TestRenderWeeklyGrowthSVG(t *testing.T) {
	axisMax, step := niceWeeklyAxisScale(1258)
	if axisMax != 1400 || step != 200 {
		t.Errorf("expected axisMax=1400 step=200 for maxVal=1258, got axisMax=%d step=%d", axisMax, step)
	}

	if got := formatShortWeekRange("2026-10-19", "2026-10-25", false); got != "19–25 Oct" {
		t.Errorf("unexpected same-month week label: %q", got)
	}
	if got := formatShortWeekRange("2026-10-26", "2026-11-01", false); got != "26 Oct–1 Nov" {
		t.Errorf("unexpected cross-month week label: %q", got)
	}

	weeks := []WeeklyTrendItem{
		{WeekStart: "2026-12-07", WeekEnd: "2026-12-13", Events: 978, Remasters: 696, Sysinstalls: 282, NewMachines: 531},
		{WeekStart: "2026-12-14", WeekEnd: "2026-12-20", Events: 948, Remasters: 731, Sysinstalls: 217, NewMachines: 431},
	}
	sum := CensusSummary{
		TotalEvents:    1926,
		UniqueMachines: 962,
		ByAction:       map[string]int{"remaster": 1427, "sysinstall": 499},
		WeeklyGrowth:   weeks,
		DailyGrowth: []DailyTrendItem{
			{Label: "Yesterday", Date: "2026-12-18", Events: 120, Remasters: 80, Sysinstalls: 40, NewMachines: 55},
			{Label: "Today", Date: "2026-12-19", Events: 65, Remasters: 45, Sysinstalls: 20, NewMachines: 30},
		},
	}

	htmlOut := renderHTMLSummary(sum)
	for _, want := range []string{
		`id="weekly-growth"`,
		`>Weekly</a>`,
		`<svg xmlns="http://www.w3.org/2000/svg" class="weekly-chart-svg"`,
		`New Machines`,
		`Remasters`,
		`Sysinstalls`,
		`7–13 Dec`,
		`14–20 Dec*`,
		`*Week 14–20 Dec in progress (UTC)`,
		`978`,
		`531`,
		`948`,
		`431`,
		`id="daily-growth"`,
		`>Daily</a>`,
	} {
		if !strings.Contains(htmlOut, want) {
			t.Errorf("expected HTML summary with WeeklyGrowth SVG to contain %q", want)
		}
	}

	// Ensure #weekly-growth no longer renders an HTML <table> inside its panel
	wgStart := strings.Index(htmlOut, `id="weekly-growth"`)
	dgStart := strings.Index(htmlOut, `id="daily-growth"`)
	if wgStart == -1 || dgStart == -1 || wgStart >= dgStart {
		t.Fatalf("expected #weekly-growth before #daily-growth")
	}
	weeklyPanel := htmlOut[wgStart:dgStart]
	if strings.Contains(weeklyPanel, "<table>") {
		t.Errorf("expected #weekly-growth panel to render SVG chart instead of <table>")
	}

	// Validate generated SVG is well-formed XML
	svgRaw := string(renderWeeklyGrowthSVG(weeks, "2026-12-19"))
	dec := xml.NewDecoder(strings.NewReader(svgRaw))
	for {
		if _, err := dec.Token(); err != nil {
			if err == io.EOF {
				break
			}
			t.Fatalf("generated WeeklyGrowth SVG is not valid XML: %v\nSVG:\n%s", err, svgRaw)
		}
	}
}

func TestRenderDailyGrowthSVG(t *testing.T) {
	if got := formatDayWeekdayLabel("2026-12-28", ""); got != "Monday" {
		t.Errorf("expected Monday for 2026-12-28, got %q", got)
	}
	if got := formatDayWeekdayLabel("2027-01-01", ""); got != "Friday" {
		t.Errorf("expected Friday for 2027-01-01, got %q", got)
	}

	var days []DailyTrendItem
	start := time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC) // Friday .. Friday (8 days)
	for i := 0; i < 8; i++ {
		d := start.AddDate(0, 0, i)
		days = append(days, DailyTrendItem{
			Label:       d.Weekday().String(),
			Date:        d.Format("2006-01-02"),
			Events:      60 + i*10,
			Remasters:   40 + i*6,
			Sysinstalls: 20 + i*4,
			NewMachines: 18 + i*2,
		})
	}

	sum := CensusSummary{
		TotalEvents:    630,
		UniqueMachines: 168,
		ByAction:       map[string]int{"remaster": 406, "sysinstall": 224},
		WeeklyGrowth: []WeeklyTrendItem{
			{WeekStart: "2026-12-28", WeekEnd: "2027-01-03", Events: 500, Remasters: 300, Sysinstalls: 200, NewMachines: 120},
		},
		DailyGrowth: days,
	}

	htmlOut := renderHTMLSummary(sum)
	for _, want := range []string{
		`id="daily-growth"`,
		`>Daily</a>`,
		`<svg xmlns="http://www.w3.org/2000/svg" class="daily-chart-svg"`,
		`aria-label="Daily chart"`,
		`Saturday`,
		`Sunday`,
		`Monday`,
		`Tuesday`,
		`Wednesday`,
		`Thursday`,
		`Friday*`,
		`*Friday in progress (UTC)`,
		`Thursday (2026-12-31)`,
		`Friday (2027-01-01)`,
	} {
		if !strings.Contains(htmlOut, want) {
			t.Errorf("expected HTML summary with DailyGrowth SVG to contain %q", want)
		}
	}

	// Ensure #daily-growth renders an SVG chart instead of <table>
	dgStart := strings.Index(htmlOut, `id="daily-growth"`)
	if dgStart == -1 {
		t.Fatalf("missing #daily-growth panel")
	}
	dgEnd := strings.Index(htmlOut[dgStart:], "</section>")
	if dgEnd == -1 {
		t.Fatalf("unclosed #daily-growth section")
	}
	dailyPanel := htmlOut[dgStart : dgStart+dgEnd]
	if strings.Contains(dailyPanel, "<table>") {
		t.Errorf("expected #daily-growth panel to render SVG chart instead of <table>")
	}

	// Validate generated DailyGrowth SVG is well-formed XML
	svgRaw := string(renderDailyGrowthSVG(days, "2027-01-01"))
	dec := xml.NewDecoder(strings.NewReader(svgRaw))
	for {
		if _, err := dec.Token(); err != nil {
			if err == io.EOF {
				break
			}
			t.Fatalf("generated DailyGrowth SVG is not valid XML: %v\nSVG:\n%s", err, svgRaw)
		}
	}
}

func TestRenderWorldMapSVG(t *testing.T) {
	sum := CensusSummary{
		TotalEvents:    100,
		UniqueMachines: 60,
		Filters:        &CensusFilter{Distro: "debian"},
		ByCountry: map[string]int{
			"IT": 45,
			"US": 30,
			"TW": 15,
			"SG": 6,
			"XX": 4,
		},
		WeeklyGrowth: []WeeklyTrendItem{
			{WeekStart: "2026-12-14", WeekEnd: "2026-12-20", Events: 100, Remasters: 60, Sysinstalls: 40, NewMachines: 60},
		},
	}

	htmlOut := renderHTMLSummary(sum)

	// Verify #arch appears first, followed directly by #world-map, then #overview (Total Events) and #recent-remasters, while #country table is preserved
	filtersIdx := strings.Index(htmlOut, `id="active-filters"`)
	archIdx := strings.Index(htmlOut, `id="arch"`)
	mapIdx := strings.Index(htmlOut, `id="world-map"`)
	overviewIdx := strings.Index(htmlOut, `id="overview"`)
	totalEventsIdx := strings.Index(htmlOut, `id="total-events"`)
	recentRemIdx := strings.Index(htmlOut, `id="recent-remasters"`)
	countryIdx := strings.Index(htmlOut, `id="country"`)
	weeklyIdx := strings.Index(htmlOut, `id="weekly-growth"`)
	if filtersIdx == -1 || archIdx == -1 || mapIdx == -1 || overviewIdx == -1 || totalEventsIdx == -1 || recentRemIdx == -1 || countryIdx == -1 || weeklyIdx == -1 {
		t.Fatalf("missing expected sections: active-filters=%d arch=%d world-map=%d overview=%d total-events=%d recent-remasters=%d country=%d weekly-growth=%d",
			filtersIdx, archIdx, mapIdx, overviewIdx, totalEventsIdx, recentRemIdx, countryIdx, weeklyIdx)
	}
	if !(filtersIdx < archIdx && archIdx < mapIdx && mapIdx < overviewIdx && overviewIdx < totalEventsIdx && totalEventsIdx < recentRemIdx && recentRemIdx < countryIdx && countryIdx < weeklyIdx) {
		t.Errorf("expected section order active-filters (%d) < arch (%d) < world-map (%d) < overview (%d) < total-events (%d) < recent-remasters (%d) < country (%d) < weekly-growth (%d)",
			filtersIdx, archIdx, mapIdx, overviewIdx, totalEventsIdx, recentRemIdx, countryIdx, weeklyIdx)
	}

	for _, want := range []string{
		`<svg xmlns="http://www.w3.org/2000/svg" class="world-map-svg"`,
		`data-country="IT"`,
		`data-country="TW"`,
		`<circle class="map-point active" data-country="SG"`,
		`href="?country=IT&amp;distro=debian"`,
		`Italy (IT) — 45 events (45.0%)`,
		`Singapore (SG) — 6 events (6.0%)`,
		`Active in 4 countries`,
		`unmapped XX: 4`,
	} {
		if !strings.Contains(htmlOut, want) {
			t.Errorf("expected world map HTML to contain %q", want)
		}
	}

	// Verify selected country filter highlights the active country
	svgSelected := string(renderWorldMapSVG(sum.ByCountry, sum.TotalEvents, CensusFilter{Country: "IT"}))
	if !strings.Contains(svgSelected, `class="map-country active selected" data-country="IT"`) {
		t.Errorf("expected filtered country IT to carry 'selected' highlight class")
	}

	// Validate generated World Map SVG is well-formed XML
	dec := xml.NewDecoder(strings.NewReader(svgSelected))
	for {
		if _, err := dec.Token(); err != nil {
			if err == io.EOF {
				break
			}
			t.Fatalf("generated WorldMap SVG is not valid XML: %v", err)
		}
	}
}

func TestTopRemastersTrophies(t *testing.T) {
	sum := CensusSummary{
		TotalEvents:    120,
		UniqueMachines: 80,
		TopRemasters: []TopRemasterItem{
			{ParentID: "gold-1111-aaaa", Country: "IT", Distro: "debian", Desktop: "xfce", Arch: "amd64", AuthorNickname: "piero", AuthorURL: "https://penguins-eggs.net", Installs: 50},
			{ParentID: "silv-2222-bbbb", Country: "US", Distro: "ubuntu", Desktop: "gnome", Arch: "arm64", Installs: 30},
			{ParentID: "bron-3333-cccc", Country: "DE", Distro: "arch", Desktop: "kde", Arch: "riscv64", Installs: 20},
			{ParentID: "four-4444-dddd", Country: "BR", Distro: "devuan", Desktop: "headless/cli", Installs: 10},
		},
	}

	htmlOut := renderHTMLSummary(sum)
	for _, want := range []string{
		`podium-row podium-gold`,
		`trophy-badge trophy-gold`,
		`1st most installed respin — Gold Cup`,
		`fill-gold" style="width:100.0%"`,
		`podium-row podium-silver`,
		`trophy-badge trophy-silver`,
		`2nd most installed respin — Silver Cup`,
		`fill-silver" style="width:60.0%"`,
		`podium-row podium-bronze`,
		`trophy-badge trophy-bronze`,
		`3rd most installed respin — Bronze Cup`,
		`fill-bronze" style="width:40.0%"`,
		`<span class="rank-badge">#4</span>`,
		`class="fill" style="width:20.0%"`,
		`title="Filter by arch: amd64">amd64</a>`,
		`title="Filter by arch: arm64">arm64</a>`,
		`title="Filter by arch: riscv64">riscv64</a>`,
	} {
		if !strings.Contains(htmlOut, want) {
			t.Errorf("expected Most installed respin HTML to contain %q", want)
		}
	}

	goldIdx := strings.Index(htmlOut, `trophy-gold`)
	silverIdx := strings.Index(htmlOut, `trophy-silver`)
	bronzeIdx := strings.Index(htmlOut, `trophy-bronze`)
	rank4Idx := strings.Index(htmlOut, `#4</span>`)
	if !(goldIdx != -1 && goldIdx < silverIdx && silverIdx < bronzeIdx && bronzeIdx < rank4Idx) {
		t.Errorf("expected podium order gold (%d) < silver (%d) < bronze (%d) < #4 (%d)", goldIdx, silverIdx, bronzeIdx, rank4Idx)
	}

	txtOut := renderTextSummary(sum)
	for _, want := range []string{
		"#1 (Gold)",
		"#2 (Silver)",
		"#3 (Bronze)",
		"#4",
		"| Rank        | Source ID | Country | Distro | Desktop | Arch    | Installs |",
		"riscv64",
	} {
		if !strings.Contains(txtOut, want) {
			t.Errorf("expected Most installed respin text summary to contain %q", want)
		}
	}
}

func TestCountryAndDistroEqualizedMax50WithOtherExpand(t *testing.T) {
	// Scenario A: 44 countries and 55 distros -> target length = min(50, 44, 55) = 44.
	// Country shows all 44 rows (no "other" button).
	// Distro shows top 43 rows + 1 "other" button row (total 44 default visible rows) + 12 hidden extra-rows inside #distro-all.
	byCountry := make(map[string]int, 52)
	for i := 1; i <= 44; i++ {
		code := fmt.Sprintf("C%02d", i)
		byCountry[code] = 300 - i
	}

	byDistro := make(map[string]int, 55)
	totalDistro := 0
	expectedDistroOtherAt44 := 0
	expectedDistroOtherAt50 := 0
	for i := 1; i <= 55; i++ {
		id := fmt.Sprintf("distro-%03d", i)
		cnt := 300 - i
		byDistro[id] = cnt
		totalDistro += cnt
		if i > 43 {
			expectedDistroOtherAt44 += cnt
		}
		if i > 49 {
			expectedDistroOtherAt50 += cnt
		}
	}

	sum := CensusSummary{
		TotalEvents:    totalDistro,
		UniqueMachines: 500,
		ByCountry:      byCountry,
		ByDistro:       byDistro,
	}

	html44 := renderHTMLSummary(sum)
	cStart := strings.Index(html44, `id="country"`)
	dStart := strings.Index(html44, `id="distro"`)
	deskStart := strings.Index(html44, `id="desktop"`)
	if cStart == -1 || dStart == -1 || deskStart == -1 {
		t.Fatalf("missing expected table panels in HTML output")
	}
	countryPanel44 := html44[cStart:dStart]
	distroPanel44 := html44[dStart:deskStart]

	if !strings.Contains(countryPanel44, `id="country-all"`) {
		t.Errorf("expected #country-all target wrapper in #country panel")
	}
	if !strings.Contains(countryPanel44, ">C44<") {
		t.Errorf("expected 44th country C44 to be visible in #country panel")
	}
	if strings.Contains(countryPanel44, `class="other-btn"`) {
		t.Errorf("expected no 'other' button in #country when all 44 countries fit")
	}

	if !strings.Contains(distroPanel44, `id="distro-all"`) {
		t.Errorf("expected #distro-all target wrapper in #distro panel")
	}
	if !strings.Contains(distroPanel44, `href="#distro-all" class="other-btn"`) || !strings.Contains(distroPanel44, `>other</a>`) {
		t.Errorf("expected 'other' button linking to #distro-all in #distro panel, got:\n%s", distroPanel44)
	}
	if strings.Contains(distroPanel44, `distro=other`) {
		t.Errorf("expected 'other' row not to render a filter URL")
	}
	if !strings.Contains(distroPanel44, fmt.Sprintf(`<td class="num">%d</td>`, expectedDistroOtherAt44)) {
		t.Errorf("expected 'other' row count %d in #distro panel at limit 44", expectedDistroOtherAt44)
	}
	// Verify default visible rows in both tables match (44 rows each):
	// Country: 44 regular <tr> in tbody (45 total <tr> including thead).
	// Distro: 43 regular <tr> + 1 other-summary-row = 44 default visible rows, plus 12 extra-row and 1 collapse-footer-row.
	if got := strings.Count(countryPanel44, "<tr>"); got != 1+44 {
		t.Errorf("expected 45 plain <tr> (1 thead + 44 rows) in #country, got %d", got)
	}
	if got := strings.Count(distroPanel44, "<tr>"); got != 1+43 {
		t.Errorf("expected 44 plain <tr> (1 thead + 43 visible rows) in #distro, got %d", got)
	}
	if got := strings.Count(distroPanel44, `<tr class="other-summary-row">`); got != 1 {
		t.Errorf("expected 1 other-summary-row in #distro, got %d", got)
	}
	if got := strings.Count(distroPanel44, `<tr class="extra-row">`); got != 12 {
		t.Errorf("expected 12 hidden extra-row items in #distro-all for CSS :target expansion, got %d", got)
	}
	// Verify hidden extra rows (44..55) are still present in the DOM inside extra-row so #distro-all reveals them
	for i := 44; i <= 55; i++ {
		wantLink := fmt.Sprintf(`>distro-%03d</a>`, i)
		if !strings.Contains(distroPanel44, wantLink) {
			t.Errorf("expected expandable #distro-all DOM to contain %s", wantLink)
		}
	}

	// Scenario B: Exactly 50 countries and 55 distros -> target length = min(50, 50, 55) = 50.
	// Country shows all 50 rows (no "other"); Distro shows top 49 + 1 "other" = 50 rows.
	for i := 45; i <= 50; i++ {
		byCountry[fmt.Sprintf("C%02d", i)] = 300 - i
	}
	html50 := renderHTMLSummary(sum)
	cStart50 := strings.Index(html50, `id="country"`)
	dStart50 := strings.Index(html50, `id="distro"`)
	deskStart50 := strings.Index(html50, `id="desktop"`)
	countryPanel50 := html50[cStart50:dStart50]
	distroPanel50 := html50[dStart50:deskStart50]

	if !strings.Contains(countryPanel50, ">C50<") || strings.Contains(countryPanel50, `class="other-btn"`) {
		t.Errorf("expected all 50 countries without 'other' button when count == 50")
	}
	if got := strings.Count(distroPanel50, "<tr>"); got != 1+49 {
		t.Errorf("expected 50 plain <tr> (1 thead + 49 visible rows) in #distro at limit 50, got %d", got)
	}
	if !strings.Contains(distroPanel50, fmt.Sprintf(`<td class="num">%d</td>`, expectedDistroOtherAt50)) {
		t.Errorf("expected 'other' count %d in #distro at limit 50", expectedDistroOtherAt50)
	}

	// Scenario C: Both exceed 50 (52 countries, 55 distros) -> both show 49 + 1 "other" = 50 rows.
	byCountry["X51"] = 2
	byCountry["X52"] = 1
	htmlBoth := renderHTMLSummary(sum)
	cStart2 := strings.Index(htmlBoth, `id="country"`)
	dStart2 := strings.Index(htmlBoth, `id="distro"`)
	countryPanel2 := htmlBoth[cStart2:dStart2]
	if !strings.Contains(countryPanel2, `href="#country-all" class="other-btn"`) {
		t.Errorf("expected 'other' button linking to #country-all when > 50 countries")
	}
	if got := strings.Count(countryPanel2, "<tr>"); got != 1+49 {
		t.Errorf("expected 49 visible country rows + 1 other row when > 50 countries, got %d plain <tr>", got)
	}
	if got := strings.Count(countryPanel2, `<tr class="extra-row">`); got != 3 {
		t.Errorf("expected 3 extra-row countries (50th..52nd) inside #country-all, got %d", got)
	}
	// The 50th..52nd countries (C50=250, X51=2, X52=1 -> sum 253) are summed in other
	if !strings.Contains(countryPanel2, `<td class="num">253</td>`) {
		t.Errorf("expected 'other' count of 253 in #country panel, got:\n%s", countryPanel2)
	}

	// Verify plain text / Markdown output also caps Country and Distro to equalized max 50 with "other"
	txtOut := renderTextSummary(sum)
	if strings.Contains(txtOut, "distro-050") || strings.Contains(txtOut, "X51") {
		t.Errorf("expected text summary to fold >49 items into other, got:\n%s", txtOut)
	}
	if strings.Count(txtOut, "| other") < 2 {
		t.Errorf("expected 'other' row in both Country and Distro markdown tables, got:\n%s", txtOut)
	}
}

func TestArchHorizontalPanelBeforeWorldMap(t *testing.T) {
	sum := CensusSummary{
		TotalEvents:    1000,
		UniqueMachines: 600,
		ByCountry:      map[string]int{"IT": 600, "US": 400},
		ByArch:         map[string]int{"amd64": 985, "arm64": 15}, // riscv64 = 0
	}

	htmlOut := renderHTMLSummary(sum)
	if strings.Contains(htmlOut, "ZgotmplZ") || strings.Contains(htmlOut, "template error") {
		t.Fatalf("unexpected template sanitization or execution error in HTML:\n%s", htmlOut)
	}

	archIdx := strings.Index(htmlOut, `id="arch"`)
	mapIdx := strings.Index(htmlOut, `id="world-map"`)
	overviewIdx := strings.Index(htmlOut, `id="overview"`)
	if !(archIdx != -1 && archIdx < mapIdx && mapIdx < overviewIdx) {
		t.Fatalf("expected #arch (%d) < #world-map (%d) < #overview (%d)", archIdx, mapIdx, overviewIdx)
	}

	archPanel := htmlOut[archIdx:mapIdx]

	// Ensure all 3 canonical architectures appear in order on one single <tr> row
	if strings.Count(archPanel, "<tr>") != 1 {
		t.Errorf("expected single horizontal <tr> row in #arch table, got %d:\n%s", strings.Count(archPanel, "<tr>"), archPanel)
	}
	amdIdx := strings.Index(archPanel, ">amd64<")
	armIdx := strings.Index(archPanel, ">arm64<")
	riscvIdx := strings.Index(archPanel, ">riscv64<")
	if !(amdIdx != -1 && amdIdx < armIdx && armIdx < riscvIdx) {
		t.Errorf("expected horizontal order amd64 (%d) < arm64 (%d) < riscv64 (%d) in:\n%s", amdIdx, armIdx, riscvIdx, archPanel)
	}

	for _, want := range []string{
		`href="#arch"`,
		`id="architecture"`,
		`>x86_64<`,
		`>aarch64<`,
		`>RISC-V<`,
		`href="?arch=amd64"`,
		`href="?arch=arm64"`,
		`>985<`,
		`>98.5%<`,
		`>15<`,
		`>1.5%<`,
		`>0<`,
		`>0.0%<`,
		`is-empty`,
	} {
		if !strings.Contains(archPanel, want) {
			t.Errorf("expected #arch panel to contain %q, got:\n%s", want, archPanel)
		}
	}
	if strings.Contains(archPanel, `href="?arch=riscv64"`) {
		t.Errorf("expected 0-event riscv64 card not to render a dead filter link when inactive")
	}

	// Verify #arch no longer appears duplicated inside .grid
	gridIdx := strings.Index(htmlOut, `<div class="grid">`)
	if gridIdx != -1 && strings.Contains(htmlOut[gridIdx:], `id="arch"`) {
		t.Errorf("expected #arch not to be duplicated inside .grid")
	}

	// Verify single-line horizontal Markdown table in plain text report
	txtOut := renderTextSummary(sum)
	for _, want := range []string{
		"### Arch",
		"amd64",
		"arm64",
		"riscv64",
		"985 (98.5%)",
		"15 (1.5%)",
		"0 (0.0%)",
	} {
		if !strings.Contains(txtOut, want) {
			t.Errorf("expected text summary to contain %q, got:\n%s", want, txtOut)
		}
	}
}

func TestArchAlphabeticalOrderWithExtraArchitectures(t *testing.T) {
	sum := CensusSummary{
		TotalEvents:    1000,
		UniqueMachines: 600,
		ByCountry:      map[string]int{"IT": 1000},
		ByArch: map[string]int{
			"riscv64": 2,
			"ppc64le": 10,
			"amd64":   960,
			"i386":    3,
			"arm64":   25,
		},
	}

	htmlOut := renderHTMLSummary(sum)
	archIdx := strings.Index(htmlOut, `id="arch"`)
	mapIdx := strings.Index(htmlOut, `id="world-map"`)
	if archIdx == -1 || mapIdx == -1 || archIdx >= mapIdx {
		t.Fatalf("missing or misordered #arch (%d) / #world-map (%d)", archIdx, mapIdx)
	}
	archPanel := htmlOut[archIdx:mapIdx]

	wantOrder := []string{"amd64", "arm64", "i386", "ppc64le", "riscv64"}

	// Check card order in #arch table
	prevCardIdx := -1
	for _, arch := range wantOrder {
		needle := `class="arch-name">` + arch + `</span>`
		idx := strings.Index(archPanel, needle)
		if idx == -1 {
			t.Fatalf("expected arch card %q in #arch panel, got:\n%s", arch, archPanel)
		}
		if idx <= prevCardIdx {
			t.Errorf("expected alphabetical card order %v, %q appeared at %d (prev %d) in:\n%s", wantOrder, arch, idx, prevCardIdx, archPanel)
		}
		prevCardIdx = idx
	}

	// Check ratio bar segment order in #arch header
	prevSegIdx := -1
	for _, arch := range wantOrder {
		needle := `title="` + arch + `:`
		idx := strings.Index(archPanel, needle)
		if idx == -1 {
			t.Fatalf("expected arch ratio segment for %q in #arch panel, got:\n%s", arch, archPanel)
		}
		if idx <= prevSegIdx {
			t.Errorf("expected alphabetical ratio segment order %v, %q appeared at %d (prev %d)", wantOrder, arch, idx, prevSegIdx)
		}
		prevSegIdx = idx
	}

	// Check plain-text / Markdown horizontal table column order
	txtOut := renderTextSummary(sum)
	archSecIdx := strings.Index(txtOut, "### Arch")
	if archSecIdx == -1 {
		t.Fatalf("missing ### Arch section in text summary:\n%s", txtOut)
	}
	txtArchSection := txtOut[archSecIdx:]
	if endIdx := strings.Index(txtArchSection[8:], "### "); endIdx != -1 {
		txtArchSection = txtArchSection[:8+endIdx]
	}
	prevTxtIdx := -1
	for _, arch := range wantOrder {
		idx := strings.Index(txtArchSection, arch)
		if idx == -1 {
			t.Fatalf("expected %q in ### Arch text table, got:\n%s", arch, txtArchSection)
		}
		if idx <= prevTxtIdx {
			t.Errorf("expected alphabetical order %v in ### Arch text table, got:\n%s", wantOrder, txtArchSection)
		}
		prevTxtIdx = idx
	}
}
