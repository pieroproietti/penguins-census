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
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"html/template"
	"math"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

//go:embed templates/*
var templateFS embed.FS

//go:embed templates/style.css
var embeddedCSS string

//go:embed templates/world_map.json
var embeddedWorldMapJSON []byte

type worldMapCountry struct {
	Code string `json:"code"`
	Name string `json:"name"`
	Path string `json:"path"`
}

type worldMapPoint struct {
	Code string  `json:"code"`
	Name string  `json:"name"`
	X    float64 `json:"x"`
	Y    float64 `json:"y"`
}

type worldMapAsset struct {
	Width     float64           `json:"width"`
	Height    float64           `json:"height"`
	Outline   string            `json:"outline"`
	Graticule string            `json:"graticule"`
	Countries []worldMapCountry `json:"countries"`
	Points    []worldMapPoint   `json:"points"`
}

var parsedWorldMap = func() worldMapAsset {
	var asset worldMapAsset
	if err := json.Unmarshal(embeddedWorldMapJSON, &asset); err != nil {
		panic("failed to parse embedded world_map.json: " + err.Error())
	}
	return asset
}()

var (
	summaryTmpl   = template.Must(template.ParseFS(templateFS, "templates/summary.html"))
	communityTmpl = template.Must(template.ParseFS(templateFS, "templates/community.html"))
)

func countryToFlag(countryCode string) string {
	countryCode = strings.ToUpper(strings.TrimSpace(countryCode))
	if countryCode == "XX" || countryCode == "" {
		return ""
	}
	if len(countryCode) == 2 && countryCode[0] >= 'A' && countryCode[0] <= 'Z' && countryCode[1] >= 'A' && countryCode[1] <= 'Z' {
		r1 := rune(0x1F1E6 + int(countryCode[0]-'A'))
		r2 := rune(0x1F1E6 + int(countryCode[1]-'A'))
		return string([]rune{r1, r2})
	}
	return ""
}

func isSafeURL(u string) bool {
	u = strings.TrimSpace(u)
	lower := strings.ToLower(u)
	return strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://")
}

func formatDistroBadge(distro DistroInfo, sys SystemInfo) string {
	id := strings.TrimSpace(distro.ID)
	codename := strings.TrimSpace(distro.Codename)
	release := strings.TrimSpace(distro.Release)
	arch := strings.TrimSpace(sys.Arch)
	desktop := strings.TrimSpace(sys.Desktop)

	if id == "" {
		id = "linux"
	}

	var versionParts []string
	if codename != "" && release != "" {
		if strings.EqualFold(codename, release) {
			versionParts = append(versionParts, codename)
		} else {
			versionParts = append(versionParts, fmt.Sprintf("%s (%s)", codename, release))
		}
	} else if codename != "" {
		versionParts = append(versionParts, codename)
	} else if release != "" {
		versionParts = append(versionParts, release)
	}

	distroStr := id
	if len(versionParts) > 0 {
		distroStr += " " + strings.Join(versionParts, " ")
	}

	var parts []string
	parts = append(parts, distroStr)

	if arch != "" {
		parts = append(parts, arch)
	}
	if desktop != "" {
		parts = append(parts, desktop)
	} else {
		parts = append(parts, "headless/cli")
	}

	return strings.Join(parts, " • ")
}

type SocialLink struct {
	Platform string
	Label    string
	URL      string
}

func buildSocialLinks(socials map[string]string, contact string) []SocialLink {
	var links []SocialLink
	seenURLs := make(map[string]bool)

	keys := make([]string, 0, len(socials))
	for k := range socials {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	for _, k := range keys {
		val := strings.TrimSpace(socials[k])
		if val == "" {
			continue
		}
		platform := strings.ToLower(strings.TrimSpace(k))
		var url string
		var label string

		switch platform {
		case "github":
			if isSafeURL(val) {
				url = val
			} else {
				handle := strings.TrimPrefix(val, "@")
				url = "https://github.com/" + handle
			}
			label = "GitHub"
		case "gitlab":
			if isSafeURL(val) {
				url = val
			} else {
				handle := strings.TrimPrefix(val, "@")
				url = "https://gitlab.com/" + handle
			}
			label = "GitLab"
		case "mastodon":
			if isSafeURL(val) {
				url = val
				parts := strings.Split(strings.TrimPrefix(strings.TrimPrefix(val, "https://"), "http://"), "/")
				if len(parts) >= 2 {
					label = parts[len(parts)-1] + "@" + parts[0]
				} else {
					label = "Mastodon"
				}
			} else {
				handle := val
				parts := strings.Split(strings.TrimPrefix(handle, "@"), "@")
				if len(parts) == 2 {
					url = fmt.Sprintf("https://%s/@%s", parts[1], parts[0])
					label = "@" + parts[0] + "@" + parts[1]
				} else {
					url = "https://mastodon.social/@" + strings.TrimPrefix(handle, "@")
					label = "Mastodon"
				}
			}
		case "telegram":
			if isSafeURL(val) {
				url = val
			} else {
				handle := strings.TrimPrefix(val, "@")
				url = "https://t.me/" + handle
			}
			label = "Telegram"
		case "matrix":
			if isSafeURL(val) {
				url = val
			} else {
				url = "https://matrix.to/#/" + val
			}
			label = "Matrix"
		case "twitter", "x":
			if isSafeURL(val) {
				url = val
			} else {
				handle := strings.TrimPrefix(val, "@")
				url = "https://x.com/" + handle
			}
			label = "X / Twitter"
		case "website", "web", "site", "blog":
			if isSafeURL(val) {
				url = val
				label = "Website"
			}
		default:
			if isSafeURL(val) {
				url = val
				label = strings.Title(platform)
			}
		}

		if url != "" && !seenURLs[url] {
			seenURLs[url] = true
			links = append(links, SocialLink{
				Platform: platform,
				Label:    label,
				URL:      url,
			})
		}
	}

	contact = strings.TrimSpace(contact)
	if contact != "" {
		if strings.HasPrefix(contact, "http://") || strings.HasPrefix(contact, "https://") {
			if !seenURLs[contact] {
				seenURLs[contact] = true
				links = append(links, SocialLink{
					Platform: "contact",
					Label:    "Contact",
					URL:      contact,
				})
			}
		} else if strings.HasPrefix(contact, "mailto:") {
			// skip mailto
		} else if strings.Contains(contact, "@") && !strings.Contains(contact, "/") {
			// email address, omit from clickable social links
		} else if !seenURLs[contact] && isSafeURL(contact) {
			seenURLs[contact] = true
			links = append(links, SocialLink{
				Platform: "contact",
				Label:    "Contact",
				URL:      contact,
			})
		}
	}

	return links
}

const maxCountryDistroTableRows = 50

func equalizedCountryDistroLimit(nCountry, nDistro int, curFilter CensusFilter) int {
	if curFilter.Country != "" || curFilter.Distro != "" || nCountry <= 1 || nDistro <= 1 {
		return maxCountryDistroTableRows
	}
	limit := maxCountryDistroTableRows
	if nCountry < limit {
		limit = nCountry
	}
	if nDistro < limit {
		limit = nDistro
	}
	return limit
}

func splitRowsWithOther(rows []TableRow, maxTotalRows int, total int) (visible []TableRow, other *TableRow, extra []TableRow) {
	if maxTotalRows <= 0 || len(rows) <= maxTotalRows {
		return rows, nil, nil
	}
	keep := maxTotalRows - 1
	if keep < 0 {
		keep = 0
	}
	visible = rows[:keep]
	extra = rows[keep:]
	otherCount := 0
	for _, r := range extra {
		otherCount += r.Count
	}
	var pct float64
	if total > 0 {
		pct = (float64(otherCount) / float64(total)) * 100.0
	}
	other = &TableRow{
		Key:     "other",
		Count:   otherCount,
		Percent: pct,
	}
	return visible, other, extra
}

func flattenRowsWithOther(rows []TableRow, maxTotalRows int, total int) []TableRow {
	visible, other, _ := splitRowsWithOther(rows, maxTotalRows, total)
	if other == nil {
		return visible
	}
	capped := make([]TableRow, len(visible), len(visible)+1)
	copy(capped, visible)
	return append(capped, *other)
}

func sortedRows(m map[string]int, total int) []TableRow {
	rows := make([]TableRow, 0, len(m))
	for k, count := range m {
		var pct float64
		if total > 0 {
			pct = (float64(count) / float64(total)) * 100.0
		}
		rows = append(rows, TableRow{
			Key:     k,
			Count:   count,
			Percent: pct,
		})
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].Count != rows[j].Count {
			return rows[i].Count > rows[j].Count
		}
		return rows[i].Key < rows[j].Key
	})
	return rows
}


func tokenizeVersion(v string) []string {
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(strings.TrimPrefix(v, "v"), "V")
	var tokens []string
	var cur strings.Builder
	lastDigit := false
	for i, r := range v {
		if r == '.' || r == '-' || r == '_' || r == '+' {
			if cur.Len() > 0 {
				tokens = append(tokens, cur.String())
				cur.Reset()
			}
			continue
		}
		isDigit := r >= '0' && r <= '9'
		if i > 0 && cur.Len() > 0 && isDigit != lastDigit {
			tokens = append(tokens, cur.String())
			cur.Reset()
		}
		cur.WriteRune(r)
		lastDigit = isDigit
	}
	if cur.Len() > 0 {
		tokens = append(tokens, cur.String())
	}
	return tokens
}

func compareVersions(a, b string) int {
	ta := tokenizeVersion(a)
	tb := tokenizeVersion(b)
	maxLen := len(ta)
	if len(tb) > maxLen {
		maxLen = len(tb)
	}
	for i := 0; i < maxLen; i++ {
		if i >= len(ta) {
			return -1
		}
		if i >= len(tb) {
			return 1
		}
		na, errA := strconv.Atoi(ta[i])
		nb, errB := strconv.Atoi(tb[i])
		if errA == nil && errB == nil {
			if na != nb {
				if na < nb {
					return -1
				}
				return 1
			}
		} else {
			if ta[i] != tb[i] {
				if ta[i] < tb[i] {
					return -1
				}
				return 1
			}
		}
	}
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}

func sortedVersionRows(m map[string]int, total int) []TableRow {
	rows := make([]TableRow, 0, len(m))
	for k, count := range m {
		var pct float64
		if total > 0 {
			pct = (float64(count) / float64(total)) * 100.0
		}
		rows = append(rows, TableRow{
			Key:     k,
			Count:   count,
			Percent: pct,
		})
	}
	sort.Slice(rows, func(i, j int) bool {
		return compareVersions(rows[i].Key, rows[j].Key) > 0
	})
	return rows
}

func formatEventDate(ts string) string {
	ts = strings.TrimSpace(ts)
	if ts == "" {
		return "-"
	}
	if t, err := time.Parse(time.RFC3339, ts); err == nil {
		return t.UTC().Format("2006-01-02 15:04:05")
	}
	if t, err := time.Parse(time.RFC3339Nano, ts); err == nil {
		return t.UTC().Format("2006-01-02 15:04:05")
	}
	if t, err := time.Parse("2006-01-02 15:04:05", ts); err == nil {
		return t.Format("2006-01-02 15:04:05")
	}
	return ts
}

func formatTimeAgo(ts string) string {
	ts = strings.TrimSpace(ts)
	if ts == "" || ts == "-" {
		return "-"
	}
	t := parseFlexibleTimestamp(ts)
	if t.IsZero() {
		return ts
	}
	d := time.Since(t)
	if d < 0 {
		d = 0
	}
	if d < time.Minute {
		secs := int(d.Seconds())
		if secs <= 5 {
			return "just now"
		}
		return fmt.Sprintf("%ds ago", secs)
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	}
	if d < 24*time.Hour {
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	}
	if d < 30*24*time.Hour {
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	}
	if d < 365*24*time.Hour {
		return fmt.Sprintf("%dmo ago", int(d.Hours()/(24*30)))
	}
	return fmt.Sprintf("%dy ago", int(d.Hours()/(24*365)))
}

func pluralRemasters(count int) string {
	if count == 1 {
		return "build"
	}
	return "builds"
}

func locDisplayHTML(locDisplay string) string {
	if locDisplay == "" {
		return ""
	}
	return fmt.Sprintf(`<div class="author-loc">%s</div>`, locDisplay)
}

type HTMLActiveFilterChip struct {
	Key       string
	Label     string
	Value     string
	RemoveURL string
}

type HTMLTableCard struct {
	ID            string
	ExpandID      string
	Title         string
	ColName       string
	Aliases       []string
	Rows          []TableRow
	OtherRow      *TableRow
	ExtraRows     []TableRow
	HiddenCount   int
	TotalDistinct int
}

func buildExpandableTableCard(id, expandID, title, colName string, rows []TableRow, maxTotalRows, totalEvents int) HTMLTableCard {
	visible, other, extra := splitRowsWithOther(rows, maxTotalRows, totalEvents)
	return HTMLTableCard{
		ID:            id,
		ExpandID:      expandID,
		Title:         title,
		ColName:       colName,
		Rows:          visible,
		OtherRow:      other,
		ExtraRows:     extra,
		HiddenCount:   len(extra),
		TotalDistinct: len(rows),
	}
}

type HTMLArchItem struct {
	Key        string
	ISALabel   string
	Tier       string
	Count      int
	Percent    float64
	BarPercent float64
	HasEvents  bool
	FilterURL  string
	Active     bool
}

type HTMLAuthorSummaryItem struct {
	Nickname           string
	Link               template.URL
	LocationDisplay    string
	ISOBadge           string
	MachinesCount      int
	RemasterCount      int
	InstallsCount      int
	LiveDistrosSummary string
	SourceURL          string
}

// Deprecated alias
type HTMLArtisanSummaryItem = HTMLAuthorSummaryItem

type HTMLRecentEventItem struct {
	Date                   string
	Country                string
	CountryFilterURL       string
	CountryActive          bool
	Distro                 string
	DistroFilterURL        string
	DistroActive           bool
	AuthorNickname         string
	AuthorURL              template.URL
	Desktop                string
	DesktopFilterURL       string
	DesktopActive          bool
	DisplayServer          string
	DisplayServerFilterURL string
	DisplayServerActive    bool
	Arch                   string
	ArchFilterURL          string
	ArchActive             bool
	EggsVersion            string
	VersionFilterURL       string
	VersionActive          bool
	Clone                  bool
	Remaster               bool
	Sysinstall             bool
}

type HTMLWeeklyTrendItem struct {
	WeekRange   string
	Events      int
	Remasters   int
	Sysinstalls int
	NewMachines int
}

type HTMLDailyTrendItem struct {
	DayLabel    string
	Events      int
	Remasters   int
	Sysinstalls int
	NewMachines int
}

type HTMLTopRemasterItem struct {
	Rank             int
	Tier             string
	TierLabel        string
	ShortID          string
	Country          string
	CountryFilterURL string
	CountryActive    bool
	Distro           string
	DistroFilterURL  string
	DistroActive     bool
	AuthorNickname   string
	AuthorURL        template.URL
	Desktop          string
	DesktopFilterURL string
	DesktopActive    bool
	Arch             string
	ArchFilterURL    string
	ArchActive       bool
	Installs         int
	InstallPercent   float64
}

type HTMLSummaryView struct {
	CSS                  template.CSS
	LatestVersion        string
	LatestDownloads      int
	HasLatestDownloads   bool
	PackagesDownloads    int
	HasPackagesDownloads bool
	NakedDownloads       int
	HasNakedDownloads    bool
	LatestReleaseURL     template.URL
	PackagesURL        template.URL
	NakedURL           template.URL
	ColibriURL         template.URL
	TxtFormatURL       string
	JSONFormatURL      string
	ActiveFilters      []HTMLActiveFilterChip
	ClearFiltersURL    string
	TotalEvents       int
	UniqueMachines    int
	RemasterCount     int
	RemasterClones    int
	SysinstallCount    int
	SysinstallClones   int
	ArchItems          []HTMLArchItem
	Tables             []HTMLTableCard
	Authors           []HTMLAuthorSummaryItem
	Artisans          []HTMLAuthorSummaryItem // Compatibility
	WorldMapSVG       template.HTML
	WeeklyGrowth      []HTMLWeeklyTrendItem
	WeeklyGrowthSVG   template.HTML
	DailyGrowth       []HTMLDailyTrendItem
	DailyGrowthSVG    template.HTML
	TopRemasters      []HTMLTopRemasterItem
	RecentEvents      []HTMLRecentEventItem
	RecentSysinstalls []HTMLRecentEventItem
	RecentRemasters   []HTMLRecentEventItem
}

type HTMLLiveDistroItem struct {
	Badge    string
	Count    int
	LastSeen string
}

type HTMLAuthorCard struct {
	AuthorID          string
	DisplayName       string
	AvatarURL         template.URL
	ProfileURL        template.URL
	HasLatestRemaster bool
	MachinesCount     int
	RemasterCount     int
	InstallsCount     int
	PluralBuilds      string
	ISOBadge          string
	LastBuildDate     string
	LiveDistros       []HTMLLiveDistroItem
}

// Deprecated alias
type HTMLArtisanCard = HTMLAuthorCard

type HTMLCommunityView struct {
	CSS               template.CSS
	GitHubAuthEnabled bool
	TotalAuthors      int
	TotalArtisans     int // Compatibility
	TotalRemasters    int
	TotalInstalls     int
	TotalCountries    int
	Authors           []HTMLAuthorCard
	Artisans          []HTMLAuthorCard // Compatibility
}

func buildFilterQuery(f CensusFilter, extraFormat string) string {
	type kv struct{ k, v string }
	var pairs []kv
	if f.Country != "" {
		pairs = append(pairs, kv{"country", f.Country})
	}
	if f.Distro != "" {
		pairs = append(pairs, kv{"distro", f.Distro})
	}
	if f.Desktop != "" {
		pairs = append(pairs, kv{"desktop", f.Desktop})
	}
	if f.DisplayServer != "" {
		pairs = append(pairs, kv{"display_server", f.DisplayServer})
	}
	if f.Version != "" {
		pairs = append(pairs, kv{"version", f.Version})
	}
	if f.Init != "" {
		pairs = append(pairs, kv{"init", f.Init})
	}
	if f.Virt != "" {
		pairs = append(pairs, kv{"virt", f.Virt})
	}
	if f.Arch != "" {
		pairs = append(pairs, kv{"arch", f.Arch})
	}
	if extraFormat != "" {
		pairs = append(pairs, kv{"format", extraFormat})
	}
	if len(pairs) == 0 {
		return "?"
	}
	parts := make([]string, 0, len(pairs))
	for _, p := range pairs {
		parts = append(parts, url.QueryEscape(p.k)+"="+url.QueryEscape(p.v))
	}
	return "?" + strings.Join(parts, "&")
}

func toggleFilterURL(base CensusFilter, field, val string) (string, bool) {
	val = strings.TrimSpace(val)
	if val == "" {
		return "", false
	}
	next := base
	active := false
	switch field {
	case "country":
		if strings.EqualFold(base.Country, val) {
			next.Country = ""
			active = true
		} else {
			next.Country = val
		}
	case "distro":
		if strings.EqualFold(base.Distro, val) {
			next.Distro = ""
			active = true
		} else {
			next.Distro = val
		}
	case "desktop":
		if strings.EqualFold(base.Desktop, val) {
			next.Desktop = ""
			active = true
		} else {
			next.Desktop = val
		}
	case "display_server":
		if strings.EqualFold(base.DisplayServer, val) {
			next.DisplayServer = ""
			active = true
		} else {
			next.DisplayServer = val
		}
	case "version":
		if strings.EqualFold(base.Version, val) {
			next.Version = ""
			active = true
		} else {
			next.Version = val
		}
	case "init":
		if strings.EqualFold(base.Init, val) {
			next.Init = ""
			active = true
		} else {
			next.Init = val
		}
	case "virt":
		if strings.EqualFold(base.Virt, val) {
			next.Virt = ""
			active = true
		} else {
			next.Virt = val
		}
	case "arch":
		if strings.EqualFold(base.Arch, val) {
			next.Arch = ""
			active = true
		} else {
			next.Arch = val
		}
	}
	return buildFilterQuery(next, ""), active
}

func withRowFilters(rows []TableRow, base CensusFilter, field string) []TableRow {
	for i := range rows {
		rows[i].FilterURL, rows[i].Active = toggleFilterURL(base, field, rows[i].Key)
	}
	return rows
}

func buildArchItems(byArch map[string]int, total int, curFilter CensusFilter) []HTMLArchItem {
	type archSpec struct {
		key      string
		isaLabel string
		tier     string
	}
	primary := []archSpec{
		{key: "amd64", isaLabel: "x86_64", tier: "amd64"},
		{key: "arm64", isaLabel: "aarch64", tier: "arm64"},
		{key: "riscv64", isaLabel: "RISC-V", tier: "riscv64"},
	}

	normCounts := make(map[string]int, len(byArch))
	extraMap := make(map[string]int)
	for rawKey, cnt := range byArch {
		k := strings.ToLower(strings.TrimSpace(rawKey))
		if k == "" {
			continue
		}
		switch k {
		case "amd64", "arm64", "riscv64":
			normCounts[k] += cnt
		default:
			if cnt > 0 {
				extraMap[strings.TrimSpace(rawKey)] += cnt
			}
		}
	}

	makeItem := func(key, isaLabel, tier string, cnt int) HTMLArchItem {
		var pct float64
		if total > 0 && cnt > 0 {
			pct = (float64(cnt) / float64(total)) * 100.0
		}
		barPct := 0.0
		if cnt > 0 {
			barPct = pct
			if barPct < 3.0 {
				barPct = 3.0
			} else if barPct > 100.0 {
				barPct = 100.0
			}
		}
		filterURL, active := toggleFilterURL(curFilter, "arch", key)
		if cnt <= 0 && !active {
			filterURL = ""
		}
		return HTMLArchItem{
			Key:        key,
			ISALabel:   isaLabel,
			Tier:       tier,
			Count:      cnt,
			Percent:    pct,
			BarPercent: barPct,
			HasEvents:  cnt > 0,
			FilterURL:  filterURL,
			Active:     active,
		}
	}

	items := make([]HTMLArchItem, 0, len(primary)+len(extraMap))
	for _, p := range primary {
		items = append(items, makeItem(p.key, p.isaLabel, p.tier, normCounts[p.key]))
	}
	for key, cnt := range extraMap {
		items = append(items, makeItem(key, "", "other", cnt))
	}
	sort.Slice(items, func(i, j int) bool {
		ki := strings.ToLower(items[i].Key)
		kj := strings.ToLower(items[j].Key)
		if ki != kj {
			return ki < kj
		}
		return items[i].Key < items[j].Key
	})
	return items
}

func buildActiveFilterChips(f CensusFilter) []HTMLActiveFilterChip {
	var chips []HTMLActiveFilterChip
	add := func(key, label, val string) {
		if val == "" {
			return
		}
		remURL, _ := toggleFilterURL(f, key, val)
		chips = append(chips, HTMLActiveFilterChip{
			Key:       key,
			Label:     label,
			Value:     val,
			RemoveURL: remURL,
		})
	}
	add("country", "Country", f.Country)
	add("distro", "Distro", f.Distro)
	add("desktop", "Desktop", f.Desktop)
	add("display_server", "Display Server", f.DisplayServer)
	add("version", "Version", f.Version)
	add("init", "Init", f.Init)
	add("virt", "Virt", f.Virt)
	add("arch", "Arch", f.Arch)
	return chips
}

func lerpByte(a, b uint8, t float64) uint8 {
	v := float64(a) + (float64(b)-float64(a))*t
	if v <= 0 {
		return 0
	}
	if v >= 255 {
		return 255
	}
	return uint8(math.Round(v))
}

func choroplethColor(count, maxCount int) string {
	if count <= 0 {
		return "#162236"
	}
	var t float64
	if maxCount <= 1 {
		t = 1.0
	} else {
		t = math.Log(float64(count)) / math.Log(float64(maxCount))
		if t < 0 {
			t = 0
		}
		if t > 1 {
			t = 1
		}
	}
	// 4-stop dark-theme cyan ramp: #0e4a70 -> #0284c7 -> #38bdf8 -> #bae6fd
	type rgb struct{ r, g, b uint8 }
	stops := []rgb{
		{14, 74, 112},
		{2, 132, 199},
		{56, 189, 248},
		{186, 230, 253},
	}
	scaled := t * float64(len(stops)-1)
	idx := int(math.Floor(scaled))
	if idx >= len(stops)-1 {
		last := stops[len(stops)-1]
		return fmt.Sprintf("#%02x%02x%02x", last.r, last.g, last.b)
	}
	frac := scaled - float64(idx)
	c0, c1 := stops[idx], stops[idx+1]
	return fmt.Sprintf("#%02x%02x%02x",
		lerpByte(c0.r, c1.r, frac),
		lerpByte(c0.g, c1.g, frac),
		lerpByte(c0.b, c1.b, frac))
}

func renderWorldMapSVG(byCountry map[string]int, totalEvents int, curFilter CensusFilter) template.HTML {
	if totalEvents <= 0 || len(parsedWorldMap.Countries) == 0 {
		return ""
	}

	normCounts := make(map[string]int, len(byCountry))
	maxCount := 0
	activeCountries := 0
	xxCount := 0
	for rawCode, cnt := range byCountry {
		if cnt <= 0 {
			continue
		}
		code := strings.ToUpper(strings.TrimSpace(rawCode))
		if code == "" || code == "XX" {
			xxCount += cnt
			continue
		}
		normCounts[code] += cnt
	}
	for _, cnt := range normCounts {
		activeCountries++
		if cnt > maxCount {
			maxCount = cnt
		}
	}
	if maxCount == 0 {
		maxCount = 1
	}

	svgW := parsedWorldMap.Width
	svgH := parsedWorldMap.Height + 36.0
	legendY := parsedWorldMap.Height + 21.0

	var b strings.Builder
	b.Grow(110 * 1024)
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" class="world-map-svg" viewBox="0 0 %.0f %.0f" role="img" aria-label="World distribution choropleth map">`, svgW, svgH)
	b.WriteString(`<defs><linearGradient id="world-heat-grad" x1="0%" y1="0%" x2="100%" y2="0%">`)
	b.WriteString(`<stop offset="0%" stop-color="#0e4a70"/>`)
	b.WriteString(`<stop offset="35%" stop-color="#0284c7"/>`)
	b.WriteString(`<stop offset="72%" stop-color="#38bdf8"/>`)
	b.WriteString(`<stop offset="100%" stop-color="#bae6fd"/>`)
	b.WriteString(`</linearGradient></defs>`)

	// Robinson globe ocean & graticule
	if parsedWorldMap.Outline != "" {
		fmt.Fprintf(&b, `<path class="map-ocean" d="%s" fill="rgba(15, 23, 42, 0.55)" stroke="rgba(148, 163, 184, 0.18)" stroke-width="1"/>`, parsedWorldMap.Outline)
	}
	if parsedWorldMap.Graticule != "" {
		fmt.Fprintf(&b, `<path class="map-graticule" d="%s" fill="none" stroke="rgba(148, 163, 184, 0.09)" stroke-width="0.8" stroke-dasharray="3 3"/>`, parsedWorldMap.Graticule)
	}

	formatTooltip := func(code, name string, cnt int) string {
		flag := countryToFlag(code)
		prefix := name + " (" + code + ")"
		if flag != "" {
			prefix = flag + " " + prefix
		}
		if cnt <= 0 {
			return prefix + " — 0 events"
		}
		pct := (float64(cnt) / float64(totalEvents)) * 100.0
		word := "events"
		if cnt == 1 {
			word = "event"
		}
		return fmt.Sprintf("%s — %d %s (%.1f%%)", prefix, cnt, word, pct)
	}

	// Layer 1: Inactive country polygons
	for _, c := range parsedWorldMap.Countries {
		if normCounts[c.Code] > 0 || strings.EqualFold(curFilter.Country, c.Code) {
			continue
		}
		fmt.Fprintf(&b, `<path class="map-country inactive" data-country="%s" d="%s" fill="#162236" stroke="#293b54" stroke-width="0.55"><title>%s</title></path>`,
			c.Code, c.Path, template.HTMLEscapeString(formatTooltip(c.Code, c.Name, 0)))
	}

	// Layer 2: Active (unselected) country polygons, clickable to filter
	var selectedPolys []worldMapCountry
	for _, c := range parsedWorldMap.Countries {
		cnt := normCounts[c.Code]
		isSelected := strings.EqualFold(curFilter.Country, c.Code)
		if isSelected {
			selectedPolys = append(selectedPolys, c)
			continue
		}
		if cnt <= 0 {
			continue
		}
		filterURL, _ := toggleFilterURL(curFilter, "country", c.Code)
		fill := choroplethColor(cnt, maxCount)
		fmt.Fprintf(&b, `<a href="%s" class="map-country-link"><path class="map-country active" data-country="%s" d="%s" fill="%s" stroke="#0f172a" stroke-width="0.65"><title>%s</title></path></a>`,
			template.HTMLEscapeString(filterURL), c.Code, c.Path, fill, template.HTMLEscapeString(formatTooltip(c.Code, c.Name, cnt)))
	}

	// Layer 3: Active microstates / small islands (circles)
	for _, pt := range parsedWorldMap.Points {
		cnt := normCounts[pt.Code]
		isSelected := strings.EqualFold(curFilter.Country, pt.Code)
		if cnt <= 0 && !isSelected {
			continue
		}
		filterURL, _ := toggleFilterURL(curFilter, "country", pt.Code)
		fill := choroplethColor(cnt, maxCount)
		stroke := "#0f172a"
		sw := "1.1"
		r := "3.6"
		if isSelected {
			fill = "#f97316"
			stroke = "#f8fafc"
			sw = "1.6"
			r = "4.8"
		}
		fmt.Fprintf(&b, `<a href="%s" class="map-country-link"><circle class="map-point active" data-country="%s" cx="%.1f" cy="%.1f" r="%s" fill="%s" stroke="%s" stroke-width="%s"><title>%s</title></circle></a>`,
			template.HTMLEscapeString(filterURL), pt.Code, pt.X, pt.Y, r, fill, stroke, sw, template.HTMLEscapeString(formatTooltip(pt.Code, pt.Name, cnt)))
	}

	// Layer 4: Currently filtered country drawn on top with crisp highlight
	for _, c := range selectedPolys {
		cnt := normCounts[c.Code]
		filterURL, _ := toggleFilterURL(curFilter, "country", c.Code)
		fmt.Fprintf(&b, `<a href="%s" class="map-country-link"><path class="map-country active selected" data-country="%s" d="%s" fill="#f97316" stroke="#f8fafc" stroke-width="1.3"><title>%s</title></path></a>`,
			template.HTMLEscapeString(filterURL), c.Code, c.Path, template.HTMLEscapeString(formatTooltip(c.Code, c.Name, cnt)))
	}

	// Bottom summary & logarithmic colorbar
	countryWord := "countries"
	if activeCountries == 1 {
		countryWord = "country"
	}
	summaryLabel := fmt.Sprintf("Active in %d %s • Click a country to filter", activeCountries, countryWord)
	if xxCount > 0 {
		summaryLabel += fmt.Sprintf(" (unmapped XX: %d)", xxCount)
	}
	fmt.Fprintf(&b, `<text x="20" y="%.1f" fill="#94a3b8" font-size="12">%s</text>`,
		legendY, template.HTMLEscapeString(summaryLabel))

	if activeCountries > 0 {
		fmt.Fprintf(&b, `<text x="728" y="%.1f" text-anchor="end" fill="#94a3b8" font-size="11.5">Events (log):</text>`, legendY)
		fmt.Fprintf(&b, `<text x="748" y="%.1f" text-anchor="end" fill="#cbd5e1" font-size="11.5">1</text>`, legendY)
		fmt.Fprintf(&b, `<rect x="754" y="%.1f" width="160" height="10" rx="5" fill="url(#world-heat-grad)" stroke="#334155" stroke-width="1"/>`, legendY-9.0)
		fmt.Fprintf(&b, `<text x="920" y="%.1f" text-anchor="start" fill="#cbd5e1" font-size="11.5" font-weight="600">%d</text>`, legendY, maxCount)
	}

	b.WriteString(`</svg>`)
	return template.HTML(b.String())
}

func niceWeeklyAxisScale(maxVal int) (int, int) {
	if maxVal <= 0 {
		return 10, 2
	}
	padded := int(math.Ceil(float64(maxVal) * 1.08))
	if padded <= maxVal {
		padded = maxVal + 1
	}
	for mag := 1; ; mag *= 10 {
		for _, mult := range []int{1, 2, 5} {
			step := mult * mag
			if step <= 0 {
				continue
			}
			ticks := (padded + step - 1) / step
			if ticks <= 8 {
				if ticks < 2 {
					ticks = 2
				}
				return ticks * step, step
			}
		}
	}
}

func formatShortWeekRange(ws, we string, includeYear bool) string {
	tStart, errS := time.Parse("2006-01-02", ws)
	tEnd, errE := time.Parse("2006-01-02", we)
	if errS != nil || errE != nil {
		return ws + " .. " + we
	}
	yearSuffix := ""
	if includeYear || tStart.Year() != tEnd.Year() {
		yearSuffix = fmt.Sprintf(" '%02d", tEnd.Year()%100)
	}
	if tStart.Year() == tEnd.Year() && tStart.Month() == tEnd.Month() {
		return fmt.Sprintf("%d–%d %s%s", tStart.Day(), tEnd.Day(), tEnd.Format("Jan"), yearSuffix)
	}
	return fmt.Sprintf("%d %s–%d %s%s", tStart.Day(), tStart.Format("Jan"), tEnd.Day(), tEnd.Format("Jan"), yearSuffix)
}

func formatDayWeekdayLabel(dateStr, fallbackLabel string) string {
	if t, err := time.Parse("2006-01-02", dateStr); err == nil {
		return t.Weekday().String()
	}
	return fallbackLabel
}

func renderWeeklyGrowthSVG(weeks []WeeklyTrendItem, todayUTC string) template.HTML {
	n := len(weeks)
	if n == 0 {
		return ""
	}

	maxVal := 0
	for _, w := range weeks {
		if w.Events > maxVal {
			maxVal = w.Events
		}
		if sum := w.Remasters + w.Sysinstalls; sum > maxVal {
			maxVal = sum
		}
		if w.NewMachines > maxVal {
			maxVal = w.NewMachines
		}
	}
	axisMax, step := niceWeeklyAxisScale(maxVal)

	const (
		svgW       = 1060.0
		svgH       = 446.0
		plotLeft   = 68.0
		plotRight  = 1036.0
		plotTop    = 48.0
		plotBottom = 364.0
		plotW      = plotRight - plotLeft
		plotH      = plotBottom - plotTop
	)

	yFor := func(v int) float64 {
		if v <= 0 {
			return plotBottom
		}
		if v >= axisMax {
			return plotTop
		}
		return plotBottom - (float64(v)/float64(axisMax))*plotH
	}

	multiYear := len(weeks[0].WeekStart) >= 4 && len(weeks[n-1].WeekEnd) >= 4 &&
		weeks[0].WeekStart[:4] != weeks[n-1].WeekEnd[:4]

	slotW := plotW / float64(n)
	barW := slotW * 0.58
	if barW > 76 {
		barW = 76
	}
	if barW < 6 {
		barW = 6
	}
	labelStride := 1
	if n > 24 {
		labelStride = (n + 17) / 18
	}

	var b strings.Builder
	b.Grow(4096 + n*512)
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" class="weekly-chart-svg" viewBox="0 0 %.0f %.0f" role="img" aria-label="Weekly chart">`, svgW, svgH)

	// Top legend strip (never overlaps tall bars)
	fmt.Fprintf(&b, `<g class="chart-legend" transform="translate(%.1f, 6)">`, plotLeft)
	b.WriteString(`<rect x="0" y="0" width="388" height="28" rx="6" fill="rgba(15, 23, 42, 0.72)" stroke="#334155" stroke-width="1"/>`)
	b.WriteString(`<line x1="12" y1="14" x2="36" y2="14" stroke="#f97316" stroke-width="2.8" stroke-linecap="round"/>`)
	b.WriteString(`<circle cx="24" cy="14" r="4.5" fill="#f97316" stroke="#0f172a" stroke-width="1.2"/>`)
	b.WriteString(`<text x="44" y="18" fill="#e2e8f0" font-size="12.5" font-weight="500">New Machines</text>`)
	b.WriteString(`<rect x="150" y="8.5" width="20" height="11" rx="2.5" fill="#1f82a8"/>`)
	b.WriteString(`<text x="177" y="18" fill="#e2e8f0" font-size="12.5" font-weight="500">Remasters</text>`)
	b.WriteString(`<rect x="262" y="8.5" width="20" height="11" rx="2.5" fill="#52b8d8"/>`)
	b.WriteString(`<text x="289" y="18" fill="#e2e8f0" font-size="12.5" font-weight="500">Sysinstalls</text>`)
	b.WriteString(`</g>`)

	// Vertical gridlines per week
	for i := 0; i < n; i++ {
		cx := plotLeft + (float64(i)+0.5)*slotW
		fmt.Fprintf(&b, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="rgba(148, 163, 184, 0.12)" stroke-width="1"/>`,
			cx, plotTop, cx, plotBottom)
	}

	// Horizontal gridlines and Y-axis ticks
	for tick := 0; tick <= axisMax; tick += step {
		y := yFor(tick)
		fmt.Fprintf(&b, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="rgba(148, 163, 184, 0.18)" stroke-width="1"/>`,
			plotLeft, y, plotRight, y)
		fmt.Fprintf(&b, `<text x="%.1f" y="%.1f" text-anchor="end" fill="#cbd5e1" font-size="12.5">%d</text>`,
			plotLeft-10, y+4.5, tick)
	}

	// Y-axis rotated title
	fmt.Fprintf(&b, `<text x="16" y="%.1f" text-anchor="middle" fill="#94a3b8" font-size="12.5" transform="rotate(-90 16 %.1f)">Events / Machines</text>`,
		(plotTop+plotBottom)/2, (plotTop+plotBottom)/2)

	// Axes spines
	fmt.Fprintf(&b, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="#475569" stroke-width="1.2"/>`,
		plotLeft, plotTop, plotLeft, plotBottom)

	// Stacked bars (Remasters bottom, Sysinstalls top) + total Events above bar
	barTopYs := make([]float64, n)
	var partialRangeLabel string
	for i, w := range weeks {
		cx := plotLeft + (float64(i)+0.5)*slotW
		bx := cx - barW/2

		remY := yFor(w.Remasters)
		remH := plotBottom - remY
		sysTopVal := w.Remasters + w.Sysinstalls
		sysY := yFor(sysTopVal)
		sysH := remY - sysY
		topVal := sysTopVal
		if w.Events > topVal {
			topVal = w.Events
		}
		topY := yFor(topVal)
		barTopYs[i] = topY

		tooltip := fmt.Sprintf("%s .. %s — Events: %d (Remasters: %d, Sysinstalls: %d, New Machines: %d)",
			w.WeekStart, w.WeekEnd, w.Events, w.Remasters, w.Sysinstalls, w.NewMachines)
		fmt.Fprintf(&b, `<g class="week-bar"><title>%s</title>`, template.HTMLEscapeString(tooltip))

		if remH > 0 {
			fmt.Fprintf(&b, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" fill="#1f82a8"/>`,
				bx, remY, barW, remH)
		}
		if sysH > 0 {
			fmt.Fprintf(&b, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" fill="#52b8d8"/>`,
				bx, sysY, barW, sysH)
		}
		if remH > 1 && sysH > 1 {
			fmt.Fprintf(&b, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="#1e293b" stroke-width="1.2"/>`,
				bx, remY, bx+barW, remY)
		}
		if w.Events > sysTopVal {
			otherH := sysY - topY
			if otherH > 0 {
				fmt.Fprintf(&b, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" fill="#64748b"/>`,
					bx, topY, barW, otherH)
			}
		}

		if slotW >= 26 {
			fmt.Fprintf(&b, `<text x="%.1f" y="%.1f" text-anchor="middle" fill="#f8fafc" font-size="12.5" font-weight="700">%d</text>`,
				cx, topY-8, w.Events)
		}
		b.WriteString(`</g>`)

		// X-axis tick & short week label
		isPartial := todayUTC != "" && todayUTC >= w.WeekStart && todayUTC <= w.WeekEnd
		shortLbl := formatShortWeekRange(w.WeekStart, w.WeekEnd, multiYear)
		if isPartial {
			partialRangeLabel = shortLbl
			shortLbl += "*"
		}
		fmt.Fprintf(&b, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="#475569" stroke-width="1"/>`,
			cx, plotBottom, cx, plotBottom+5)
		if i%labelStride == 0 || i == n-1 {
			lx := cx + 6
			ly := plotBottom + 17
			fmt.Fprintf(&b, `<text x="%.1f" y="%.1f" text-anchor="end" fill="#cbd5e1" font-size="12" transform="rotate(-22 %.1f %.1f)">%s</text>`,
				lx, ly, lx, ly, template.HTMLEscapeString(shortLbl))
		}
	}

	// Bottom X-axis spine
	fmt.Fprintf(&b, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="#475569" stroke-width="1.2"/>`,
		plotLeft, plotBottom, plotRight, plotBottom)

	// Overlaid New Machines line
	if n > 1 {
		var pathBuf strings.Builder
		for i, w := range weeks {
			cx := plotLeft + (float64(i)+0.5)*slotW
			cy := yFor(w.NewMachines)
			if i == 0 {
				fmt.Fprintf(&pathBuf, "M %.1f %.1f", cx, cy)
			} else {
				fmt.Fprintf(&pathBuf, " L %.1f %.1f", cx, cy)
			}
		}
		fmt.Fprintf(&b, `<path d="%s" fill="none" stroke="#f97316" stroke-width="3" stroke-linecap="round" stroke-linejoin="round"/>`,
			pathBuf.String())
	}

	// New Machines circle markers and pill value badges
	for i, w := range weeks {
		cx := plotLeft + (float64(i)+0.5)*slotW
		cy := yFor(w.NewMachines)
		tip := fmt.Sprintf("%s .. %s — New Machines: %d", w.WeekStart, w.WeekEnd, w.NewMachines)
		fmt.Fprintf(&b, `<g class="week-machines"><title>%s</title>`, template.HTMLEscapeString(tip))
		fmt.Fprintf(&b, `<circle cx="%.1f" cy="%.1f" r="5.2" fill="#f97316" stroke="#0f172a" stroke-width="1.6"/>`, cx, cy)

		if slotW >= 30 {
			numStr := strconv.Itoa(w.NewMachines)
			pillW := float64(len(numStr))*7.2 + 11.0
			pillH := 17.0
			badgeCY := cy + 19.0
			if badgeCY+pillH/2 > plotBottom-3 {
				badgeCY = cy - 19.0
			}
			// Guard against overlapping the Events total label above the bar
			eventsBaseline := barTopYs[i] - 8.0
			if math.Abs((badgeCY+4.0)-eventsBaseline) < 14.0 {
				badgeCY = barTopYs[i] - 26.0
			}
			fmt.Fprintf(&b, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="4" fill="rgba(15, 23, 42, 0.90)" stroke="rgba(249, 115, 22, 0.65)" stroke-width="1"/>`,
				cx-pillW/2, badgeCY-pillH/2, pillW, pillH)
			fmt.Fprintf(&b, `<text x="%.1f" y="%.1f" text-anchor="middle" fill="#fb923c" font-size="11" font-weight="700">%s</text>`,
				cx, badgeCY+3.8, numStr)
		}
		b.WriteString(`</g>`)
	}

	if partialRangeLabel != "" {
		fmt.Fprintf(&b, `<text x="%.1f" y="438" text-anchor="end" fill="#94a3b8" font-size="11.5" font-style="italic">*Week %s in progress (UTC)</text>`,
			plotRight, template.HTMLEscapeString(partialRangeLabel))
	}

	b.WriteString(`</svg>`)
	return template.HTML(b.String())
}

func renderDailyGrowthSVG(days []DailyTrendItem, todayUTC string) template.HTML {
	n := len(days)
	if n == 0 {
		return ""
	}

	maxVal := 0
	for _, d := range days {
		if d.Events > maxVal {
			maxVal = d.Events
		}
		if sum := d.Remasters + d.Sysinstalls; sum > maxVal {
			maxVal = sum
		}
		if d.NewMachines > maxVal {
			maxVal = d.NewMachines
		}
	}
	axisMax, step := niceWeeklyAxisScale(maxVal)

	const (
		svgW       = 1060.0
		svgH       = 446.0
		plotLeft   = 68.0
		plotRight  = 1036.0
		plotTop    = 48.0
		plotBottom = 364.0
		plotW      = plotRight - plotLeft
		plotH      = plotBottom - plotTop
	)

	yFor := func(v int) float64 {
		if v <= 0 {
			return plotBottom
		}
		if v >= axisMax {
			return plotTop
		}
		return plotBottom - (float64(v)/float64(axisMax))*plotH
	}

	slotW := plotW / float64(n)
	barW := slotW * 0.58
	if barW > 76 {
		barW = 76
	}
	if barW < 6 {
		barW = 6
	}
	labelStride := 1
	if n > 24 {
		labelStride = (n + 17) / 18
	}

	dayDisplayTitle := func(d DailyTrendItem) string {
		weekday := formatDayWeekdayLabel(d.Date, d.Label)
		if weekday != "" && d.Date != "" {
			return fmt.Sprintf("%s (%s)", weekday, d.Date)
		}
		if d.Date != "" {
			return d.Date
		}
		return weekday
	}

	var b strings.Builder
	b.Grow(4096 + n*512)
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" class="daily-chart-svg" viewBox="0 0 %.0f %.0f" role="img" aria-label="Daily chart">`, svgW, svgH)

	// Top legend strip (never overlaps tall bars)
	fmt.Fprintf(&b, `<g class="chart-legend" transform="translate(%.1f, 6)">`, plotLeft)
	b.WriteString(`<rect x="0" y="0" width="388" height="28" rx="6" fill="rgba(15, 23, 42, 0.72)" stroke="#334155" stroke-width="1"/>`)
	b.WriteString(`<line x1="12" y1="14" x2="36" y2="14" stroke="#f97316" stroke-width="2.8" stroke-linecap="round"/>`)
	b.WriteString(`<circle cx="24" cy="14" r="4.5" fill="#f97316" stroke="#0f172a" stroke-width="1.2"/>`)
	b.WriteString(`<text x="44" y="18" fill="#e2e8f0" font-size="12.5" font-weight="500">New Machines</text>`)
	b.WriteString(`<rect x="150" y="8.5" width="20" height="11" rx="2.5" fill="#1f82a8"/>`)
	b.WriteString(`<text x="177" y="18" fill="#e2e8f0" font-size="12.5" font-weight="500">Remasters</text>`)
	b.WriteString(`<rect x="262" y="8.5" width="20" height="11" rx="2.5" fill="#52b8d8"/>`)
	b.WriteString(`<text x="289" y="18" fill="#e2e8f0" font-size="12.5" font-weight="500">Sysinstalls</text>`)
	b.WriteString(`</g>`)

	// Vertical gridlines per day
	for i := 0; i < n; i++ {
		cx := plotLeft + (float64(i)+0.5)*slotW
		fmt.Fprintf(&b, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="rgba(148, 163, 184, 0.12)" stroke-width="1"/>`,
			cx, plotTop, cx, plotBottom)
	}

	// Horizontal gridlines and Y-axis ticks
	for tick := 0; tick <= axisMax; tick += step {
		y := yFor(tick)
		fmt.Fprintf(&b, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="rgba(148, 163, 184, 0.18)" stroke-width="1"/>`,
			plotLeft, y, plotRight, y)
		fmt.Fprintf(&b, `<text x="%.1f" y="%.1f" text-anchor="end" fill="#cbd5e1" font-size="12.5">%d</text>`,
			plotLeft-10, y+4.5, tick)
	}

	// Y-axis rotated title
	fmt.Fprintf(&b, `<text x="16" y="%.1f" text-anchor="middle" fill="#94a3b8" font-size="12.5" transform="rotate(-90 16 %.1f)">Events / Machines</text>`,
		(plotTop+plotBottom)/2, (plotTop+plotBottom)/2)

	// Axes spines
	fmt.Fprintf(&b, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="#475569" stroke-width="1.2"/>`,
		plotLeft, plotTop, plotLeft, plotBottom)

	// Stacked bars (Remasters bottom, Sysinstalls top) + total Events above bar
	barTopYs := make([]float64, n)
	var partialDayLabel string
	for i, d := range days {
		cx := plotLeft + (float64(i)+0.5)*slotW
		bx := cx - barW/2

		remY := yFor(d.Remasters)
		remH := plotBottom - remY
		sysTopVal := d.Remasters + d.Sysinstalls
		sysY := yFor(sysTopVal)
		sysH := remY - sysY
		topVal := sysTopVal
		if d.Events > topVal {
			topVal = d.Events
		}
		topY := yFor(topVal)
		barTopYs[i] = topY

		tooltip := fmt.Sprintf("%s — Events: %d (Remasters: %d, Sysinstalls: %d, New Machines: %d)",
			dayDisplayTitle(d), d.Events, d.Remasters, d.Sysinstalls, d.NewMachines)
		fmt.Fprintf(&b, `<g class="day-bar"><title>%s</title>`, template.HTMLEscapeString(tooltip))

		if remH > 0 {
			fmt.Fprintf(&b, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" fill="#1f82a8"/>`,
				bx, remY, barW, remH)
		}
		if sysH > 0 {
			fmt.Fprintf(&b, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" fill="#52b8d8"/>`,
				bx, sysY, barW, sysH)
		}
		if remH > 1 && sysH > 1 {
			fmt.Fprintf(&b, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="#1e293b" stroke-width="1.2"/>`,
				bx, remY, bx+barW, remY)
		}
		if d.Events > sysTopVal {
			otherH := sysY - topY
			if otherH > 0 {
				fmt.Fprintf(&b, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" fill="#64748b"/>`,
					bx, topY, barW, otherH)
			}
		}

		if slotW >= 26 {
			fmt.Fprintf(&b, `<text x="%.1f" y="%.1f" text-anchor="middle" fill="#f8fafc" font-size="12.5" font-weight="700">%d</text>`,
				cx, topY-8, d.Events)
		}
		b.WriteString(`</g>`)

		// X-axis tick & weekday label
		isPartial := (todayUTC != "" && d.Date == todayUTC) || (todayUTC == "" && i == n-1)
		shortLbl := formatDayWeekdayLabel(d.Date, d.Label)
		if shortLbl == "" {
			shortLbl = d.Date
		}
		if isPartial {
			partialDayLabel = shortLbl
			shortLbl += "*"
		}
		fmt.Fprintf(&b, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="#475569" stroke-width="1"/>`,
			cx, plotBottom, cx, plotBottom+5)
		if i%labelStride == 0 || i == n-1 {
			lx := cx + 6
			ly := plotBottom + 17
			fmt.Fprintf(&b, `<text x="%.1f" y="%.1f" text-anchor="end" fill="#cbd5e1" font-size="12" transform="rotate(-22 %.1f %.1f)">%s</text>`,
				lx, ly, lx, ly, template.HTMLEscapeString(shortLbl))
		}
	}

	// Bottom X-axis spine
	fmt.Fprintf(&b, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="#475569" stroke-width="1.2"/>`,
		plotLeft, plotBottom, plotRight, plotBottom)

	// Overlaid New Machines line
	if n > 1 {
		var pathBuf strings.Builder
		for i, d := range days {
			cx := plotLeft + (float64(i)+0.5)*slotW
			cy := yFor(d.NewMachines)
			if i == 0 {
				fmt.Fprintf(&pathBuf, "M %.1f %.1f", cx, cy)
			} else {
				fmt.Fprintf(&pathBuf, " L %.1f %.1f", cx, cy)
			}
		}
		fmt.Fprintf(&b, `<path d="%s" fill="none" stroke="#f97316" stroke-width="3" stroke-linecap="round" stroke-linejoin="round"/>`,
			pathBuf.String())
	}

	// New Machines circle markers and pill value badges
	for i, d := range days {
		cx := plotLeft + (float64(i)+0.5)*slotW
		cy := yFor(d.NewMachines)
		tip := fmt.Sprintf("%s — New Machines: %d", dayDisplayTitle(d), d.NewMachines)
		fmt.Fprintf(&b, `<g class="day-machines"><title>%s</title>`, template.HTMLEscapeString(tip))
		fmt.Fprintf(&b, `<circle cx="%.1f" cy="%.1f" r="5.2" fill="#f97316" stroke="#0f172a" stroke-width="1.6"/>`, cx, cy)

		if slotW >= 30 {
			numStr := strconv.Itoa(d.NewMachines)
			pillW := float64(len(numStr))*7.2 + 11.0
			pillH := 17.0
			badgeCY := cy + 19.0
			if badgeCY+pillH/2 > plotBottom-3 {
				badgeCY = cy - 19.0
			}
			// Guard against overlapping the Events total label above the bar
			eventsBaseline := barTopYs[i] - 8.0
			if math.Abs((badgeCY+4.0)-eventsBaseline) < 14.0 {
				badgeCY = barTopYs[i] - 26.0
			}
			fmt.Fprintf(&b, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="4" fill="rgba(15, 23, 42, 0.90)" stroke="rgba(249, 115, 22, 0.65)" stroke-width="1"/>`,
				cx-pillW/2, badgeCY-pillH/2, pillW, pillH)
			fmt.Fprintf(&b, `<text x="%.1f" y="%.1f" text-anchor="middle" fill="#fb923c" font-size="11" font-weight="700">%s</text>`,
				cx, badgeCY+3.8, numStr)
		}
		b.WriteString(`</g>`)
	}

	if partialDayLabel != "" {
		fmt.Fprintf(&b, `<text x="%.1f" y="438" text-anchor="end" fill="#94a3b8" font-size="11.5" font-style="italic">*%s in progress (UTC)</text>`,
			plotRight, template.HTMLEscapeString(partialDayLabel))
	}

	b.WriteString(`</svg>`)
	return template.HTML(b.String())
}

func renderHTMLSummary(s CensusSummary) string {
	var curFilter CensusFilter
	if s.Filters != nil {
		curFilter = *s.Filters
	}

	archItems := buildArchItems(s.ByArch, s.TotalEvents, curFilter)

	countryRows := withRowFilters(sortedRows(s.ByCountry, s.TotalEvents), curFilter, "country")
	distroRows := withRowFilters(sortedRows(s.ByDistro, s.TotalEvents), curFilter, "distro")
	cdLimit := equalizedCountryDistroLimit(len(countryRows), len(distroRows), curFilter)

	tables := []HTMLTableCard{
		buildExpandableTableCard("country", "country-all", "Country", "Country", countryRows, cdLimit, s.TotalEvents),
		buildExpandableTableCard("distro", "distro-all", "Distro", "Distro", distroRows, cdLimit, s.TotalEvents),
		{ID: "desktop", Title: "Desktop", ColName: "Desktop", Rows: withRowFilters(sortedRows(s.ByDesktop, s.TotalEvents), curFilter, "desktop")},
		{ID: "display-server", Title: "Display Server", ColName: "Display Server", Aliases: []string{"display_server"}, Rows: withRowFilters(sortedRows(s.ByDisplayServer, s.TotalEvents), curFilter, "display_server")},
		{ID: "init-system", Title: "Init System", ColName: "Init", Aliases: []string{"init"}, Rows: withRowFilters(sortedRows(s.ByInit, s.TotalEvents), curFilter, "init")},
		{ID: "virtualization", Title: "Virtualization", ColName: "Virt", Aliases: []string{"virt"}, Rows: withRowFilters(sortedRows(s.ByVirt, s.TotalEvents), curFilter, "virt")},
	}

	rawAuthors := s.Authors
	if len(rawAuthors) == 0 && len(s.Artisans) > 0 {
		rawAuthors = s.Artisans
	}

	authorItems := make([]HTMLAuthorSummaryItem, 0, len(rawAuthors))
	for _, a := range rawAuthors {
		nick := strings.TrimSpace(a.DisplayName)
		if nick == "" {
			nick = a.AuthorID
			if len(nick) > 8 {
				nick = nick[:8]
			}
		}
		if !strings.HasPrefix(nick, "@") {
			nick = "@" + nick
		}

		country := strings.ToUpper(strings.TrimSpace(a.Country))
		flag := countryToFlag(country)
		locDisplay := ""
		if flag != "" {
			locDisplay = fmt.Sprintf("%s %s", flag, country)
		} else if country != "" {
			locDisplay = country
		}

		isoBadge := ""
		if a.LatestRemaster != nil {
			isoBadge = formatDistroBadge(a.LatestRemaster.Distro, a.LatestRemaster.System)
		}

		authorLink := a.ProfileURL
		if authorLink == "" {
			authorLink = "/api/community"
		}

		liveDistrosSummary := ""
		if len(a.LiveDistros) > 1 {
			var distros []string
			for _, ld := range a.LiveDistros {
				distros = append(distros, fmt.Sprintf("%s (%d)", ld.DistroName, ld.Count))
			}
			liveDistrosSummary = strings.Join(distros, ", ")
		}

		authorItems = append(authorItems, HTMLAuthorSummaryItem{
			Nickname:           nick,
			Link:               template.URL(authorLink),
			LocationDisplay:    locDisplay,
			ISOBadge:           isoBadge,
			MachinesCount:      a.MachinesCount,
			RemasterCount:      a.RemasterCount,
			InstallsCount:      a.InstallsCount,
			LiveDistrosSummary: liveDistrosSummary,
			SourceURL:          authorLink,
		})
	}

	toHTMLRecent := func(events []RecentEvent) []HTMLRecentEventItem {
		items := make([]HTMLRecentEventItem, 0, len(events))
		for _, e := range events {
			authorNick := e.AuthorNickname
			if authorNick == "" {
				authorNick = e.ArtisanNickname
			}
			authorURL := e.AuthorURL
			if authorURL == "" {
				authorURL = e.ArtisanURL
			}
			if authorNick != "" {
				if !strings.HasPrefix(authorNick, "@") {
					authorNick = "@" + authorNick
				}
				if !isSafeURL(authorURL) {
					authorURL = "/api/community"
				}
			}
			date := formatTimeAgo(e.Date)
			countryURL, countryActive := toggleFilterURL(curFilter, "country", e.Country)
			distroURL, distroActive := toggleFilterURL(curFilter, "distro", e.Distro)
			desktopURL, desktopActive := toggleFilterURL(curFilter, "desktop", e.Desktop)
			dsURL, dsActive := toggleFilterURL(curFilter, "display_server", e.DisplayServer)
			archURL, archActive := toggleFilterURL(curFilter, "arch", e.Arch)
			verURL, verActive := toggleFilterURL(curFilter, "version", e.EggsVersion)
			items = append(items, HTMLRecentEventItem{
				Date:                   date,
				Country:                e.Country,
				CountryFilterURL:       countryURL,
				CountryActive:          countryActive,
				Distro:                 e.Distro,
				DistroFilterURL:        distroURL,
				DistroActive:           distroActive,
				AuthorNickname:         authorNick,
				AuthorURL:              template.URL(authorURL),
				Desktop:                e.Desktop,
				DesktopFilterURL:       desktopURL,
				DesktopActive:          desktopActive,
				DisplayServer:          e.DisplayServer,
				DisplayServerFilterURL: dsURL,
				DisplayServerActive:    dsActive,
				Arch:                   e.Arch,
				ArchFilterURL:          archURL,
				ArchActive:             archActive,
				EggsVersion:            e.EggsVersion,
				VersionFilterURL:       verURL,
				VersionActive:          verActive,
				Clone:                  e.Clone,
				Remaster:               e.Remaster,
				Sysinstall:             e.Sysinstall,
			})
		}
		return items
	}

	recentItems := toHTMLRecent(s.RecentEvents)
	recentSysinstalls := toHTMLRecent(s.RecentSysinstalls)
	recentRemasters := toHTMLRecent(s.RecentRemasters)
	if len(recentSysinstalls) == 0 && len(recentRemasters) == 0 && len(recentItems) > 0 {
		for _, it := range recentItems {
			if it.Sysinstall {
				recentSysinstalls = append(recentSysinstalls, it)
			} else if it.Remaster {
				recentRemasters = append(recentRemasters, it)
			}
		}
	}

	todayUTC := ""
	if len(s.DailyGrowth) > 0 && s.DailyGrowth[len(s.DailyGrowth)-1].Date != "" {
		todayUTC = s.DailyGrowth[len(s.DailyGrowth)-1].Date
	} else {
		todayUTC = time.Now().UTC().Format("2006-01-02")
	}
	worldMapSVG := renderWorldMapSVG(s.ByCountry, s.TotalEvents, curFilter)
	weeklySVG := renderWeeklyGrowthSVG(s.WeeklyGrowth, todayUTC)
	dailySVG := renderDailyGrowthSVG(s.DailyGrowth, todayUTC)
	weeklyItems := make([]HTMLWeeklyTrendItem, 0, len(s.WeeklyGrowth))
	for _, w := range s.WeeklyGrowth {
		weeklyItems = append(weeklyItems, HTMLWeeklyTrendItem{
			WeekRange:   w.WeekStart + " .. " + w.WeekEnd,
			Events:      w.Events,
			Remasters:   w.Remasters,
			Sysinstalls: w.Sysinstalls,
			NewMachines: w.NewMachines,
		})
	}

	dailyItems := make([]HTMLDailyTrendItem, 0, len(s.DailyGrowth))
	for _, d := range s.DailyGrowth {
		dayLabel := d.Label
		if d.Date != "" {
			if dayLabel != "" {
				dayLabel = fmt.Sprintf("%s (%s)", d.Label, d.Date)
			} else {
				dayLabel = d.Date
			}
		}
		dailyItems = append(dailyItems, HTMLDailyTrendItem{
			DayLabel:    dayLabel,
			Events:      d.Events,
			Remasters:   d.Remasters,
			Sysinstalls: d.Sysinstalls,
			NewMachines: d.NewMachines,
		})
	}

	topRemasterItems := make([]HTMLTopRemasterItem, 0, len(s.TopRemasters))
	maxTopInstalls := 0
	for _, tr := range s.TopRemasters {
		if tr.Installs > maxTopInstalls {
			maxTopInstalls = tr.Installs
		}
	}
	for i, tr := range s.TopRemasters {
		rank := i + 1
		tier := ""
		tierLabel := ""
		switch rank {
		case 1:
			tier = "gold"
			tierLabel = "1st most installed respin — Gold Cup"
		case 2:
			tier = "silver"
			tierLabel = "2nd most installed respin — Silver Cup"
		case 3:
			tier = "bronze"
			tierLabel = "3rd most installed respin — Bronze Cup"
		}
		installPct := 0.0
		if maxTopInstalls > 0 && tr.Installs > 0 {
			installPct = float64(tr.Installs) * 100.0 / float64(maxTopInstalls)
		}
		shortID := tr.ParentID
		if len(shortID) > 8 {
			shortID = shortID[:8]
		}
		authorNick := tr.AuthorNickname
		authorURL := tr.AuthorURL
		if authorNick != "" {
			if !strings.HasPrefix(authorNick, "@") {
				authorNick = "@" + authorNick
			}
			if !isSafeURL(authorURL) {
				authorURL = "/api/community"
			}
		}
		countryURL, countryActive := toggleFilterURL(curFilter, "country", tr.Country)
		distroURL, distroActive := toggleFilterURL(curFilter, "distro", tr.Distro)
		desktopURL, desktopActive := toggleFilterURL(curFilter, "desktop", tr.Desktop)
		archURL, archActive := toggleFilterURL(curFilter, "arch", tr.Arch)
		topRemasterItems = append(topRemasterItems, HTMLTopRemasterItem{
			Rank:             rank,
			Tier:             tier,
			TierLabel:        tierLabel,
			ShortID:          shortID,
			Country:          tr.Country,
			CountryFilterURL: countryURL,
			CountryActive:    countryActive,
			Distro:           tr.Distro,
			DistroFilterURL:  distroURL,
			DistroActive:     distroActive,
			AuthorNickname:   authorNick,
			AuthorURL:        template.URL(authorURL),
			Desktop:          tr.Desktop,
			DesktopFilterURL: desktopURL,
			DesktopActive:    desktopActive,
			Arch:             tr.Arch,
			ArchFilterURL:    archURL,
			ArchActive:       archActive,
			Installs:         tr.Installs,
			InstallPercent:   installPct,
		})
	}

	latestVer := normalizeVersionTag(s.LatestVersion)
	if latestVer == "" {
		latestVer = latestReleaseFromVersions(s.ByVersion)
	}
	latestDownloads := s.LatestDownloads
	if latestDownloads < 0 {
		latestDownloads = 0
	}
	hasLatestDownloads := s.HasLatestDownloads || latestDownloads > 0

	packagesDownloads := s.PackagesDownloads
	if packagesDownloads < 0 {
		packagesDownloads = 0
	}
	hasPackagesDownloads := s.HasPackagesDownloads || packagesDownloads > 0

	nakedDownloads := s.NakedDownloads
	if nakedDownloads < 0 {
		nakedDownloads = 0
	}
	hasNakedDownloads := s.HasNakedDownloads || nakedDownloads > 0

	data := HTMLSummaryView{
		CSS:                  template.CSS(embeddedCSS),
		LatestVersion:        latestVer,
		LatestDownloads:      latestDownloads,
		HasLatestDownloads:   hasLatestDownloads,
		PackagesDownloads:    packagesDownloads,
		HasPackagesDownloads: hasPackagesDownloads,
		NakedDownloads:       nakedDownloads,
		HasNakedDownloads:    hasNakedDownloads,
		LatestReleaseURL:     template.URL(defaultGitHubLatestReleasePageURL),
		PackagesURL:        template.URL(defaultPackagesMirrorURL),
		NakedURL:           template.URL(defaultNakedISOsURL),
		ColibriURL:         template.URL(defaultColibriISOsURL),
		TxtFormatURL:       buildFilterQuery(curFilter, "txt"),
		JSONFormatURL:      buildFilterQuery(curFilter, "json"),
		ActiveFilters:      buildActiveFilterChips(curFilter),
		ClearFiltersURL:    "?",
		TotalEvents:       s.TotalEvents,
		UniqueMachines:    s.UniqueMachines,
		RemasterCount:     s.ByAction["remaster"],
		RemasterClones:    s.RemasterClones,
		SysinstallCount:   s.ByAction["sysinstall"],
		SysinstallClones:  s.SysinstallClones,
		ArchItems:         archItems,
		Tables:            tables,
		Authors:           authorItems,
		Artisans:          authorItems,
		WorldMapSVG:       worldMapSVG,
		WeeklyGrowth:      weeklyItems,
		WeeklyGrowthSVG:   weeklySVG,
		DailyGrowth:       dailyItems,
		DailyGrowthSVG:    dailySVG,
		TopRemasters:      topRemasterItems,
		RecentEvents:      recentItems,
		RecentSysinstalls: recentSysinstalls,
		RecentRemasters:   recentRemasters,
	}

	var buf bytes.Buffer
	if err := summaryTmpl.Execute(&buf, data); err != nil {
		return fmt.Sprintf("<!-- template error: %v -->", err)
	}
	return buf.String()
}

func renderCommunityHTML(authors []AuthorProfile, ghAuthEnabled ...bool) string {
	ghEnabled := false
	if len(ghAuthEnabled) > 0 {
		ghEnabled = ghAuthEnabled[0]
	}

	totalRemasters := 0
	totalInstalls := 0
	countriesMap := make(map[string]bool)
	cardItems := make([]HTMLAuthorCard, 0, len(authors))

	for _, a := range authors {
		totalRemasters += a.RemasterCount
		totalInstalls += a.InstallsCount
		country := strings.ToUpper(strings.TrimSpace(a.Country))
		if country != "" && country != "XX" {
			countriesMap[country] = true
		}

		nick := strings.TrimSpace(a.DisplayName)
		if nick == "" {
			nick = "author-"
			if len(a.AuthorID) >= 8 {
				nick += a.AuthorID[:8]
			} else {
				nick += a.AuthorID
			}
		}

		avatarURL := a.AvatarURL
		if avatarURL == "" {
			avatarURL = fmt.Sprintf("https://www.gravatar.com/avatar/%s?s=96&d=identicon", a.AuthorID)
		}

		profileURL := a.ProfileURL
		if profileURL == "" {
			profileURL = fmt.Sprintf("https://gravatar.com/%s", a.AuthorID)
		}

		hasLatest := a.LatestRemaster != nil
		isoBadge := ""
		lastBuildDate := ""
		if hasLatest {
			isoBadge = formatDistroBadge(a.LatestRemaster.Distro, a.LatestRemaster.System)
			lastBuildDate = formatEventDate(a.LastRemasterAt)
		}

		liveItems := make([]HTMLLiveDistroItem, 0, len(a.LiveDistros))
		for _, ld := range a.LiveDistros {
			badge := formatDistroBadge(DistroInfo{ID: ld.DistroName, Release: ld.Version}, SystemInfo{Arch: ld.Arch, Desktop: ld.Desktop})
			liveItems = append(liveItems, HTMLLiveDistroItem{
				Badge:    badge,
				Count:    ld.Count,
				LastSeen: formatEventDate(ld.LastSeen),
			})
		}

		cardItems = append(cardItems, HTMLAuthorCard{
			AuthorID:          a.AuthorID,
			DisplayName:       nick,
			AvatarURL:         template.URL(avatarURL),
			ProfileURL:        template.URL(profileURL),
			HasLatestRemaster: hasLatest,
			MachinesCount:     a.MachinesCount,
			RemasterCount:     a.RemasterCount,
			InstallsCount:     a.InstallsCount,
			PluralBuilds:      pluralRemasters(a.RemasterCount),
			ISOBadge:          isoBadge,
			LastBuildDate:     lastBuildDate,
			LiveDistros:       liveItems,
		})
	}

	data := HTMLCommunityView{
		CSS:               template.CSS(embeddedCSS),
		GitHubAuthEnabled: ghEnabled,
		TotalAuthors:      len(authors),
		TotalArtisans:     len(authors),
		TotalRemasters:    totalRemasters,
		TotalInstalls:     totalInstalls,
		TotalCountries:    len(countriesMap),
		Authors:           cardItems,
		Artisans:          cardItems,
	}

	var buf bytes.Buffer
	if err := communityTmpl.Execute(&buf, data); err != nil {
		return fmt.Sprintf("<!-- template error: %v -->", err)
	}
	return buf.String()
}
