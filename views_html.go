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
	"fmt"
	"html/template"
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
	ID      string
	Title   string
	ColName string
	Aliases []string
	Rows    []TableRow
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

type HTMLTopRemasterItem struct {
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
	Installs         int
}

type HTMLSummaryView struct {
	CSS                template.CSS
	LatestVersion      string
	LatestDownloads    int
	HasLatestDownloads bool
	LatestReleaseURL   template.URL
	TxtFormatURL       string
	JSONFormatURL      string
	ActiveFilters      []HTMLActiveFilterChip
	ClearFiltersURL    string
	TotalEvents       int
	UniqueMachines    int
	RemasterCount     int
	RemasterClones    int
	SysinstallCount   int
	SysinstallClones  int
	Tables            []HTMLTableCard
	Authors           []HTMLAuthorSummaryItem
	Artisans          []HTMLAuthorSummaryItem // Compatibility
	WeeklyGrowth      []HTMLWeeklyTrendItem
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

func renderHTMLSummary(s CensusSummary) string {
	var curFilter CensusFilter
	if s.Filters != nil {
		curFilter = *s.Filters
	}

	tables := []HTMLTableCard{
		{ID: "country", Title: "Country", ColName: "Country", Rows: withRowFilters(sortedRows(s.ByCountry, s.TotalEvents), curFilter, "country")},
		{ID: "distro", Title: "Distro", ColName: "Distro", Rows: withRowFilters(sortedRows(s.ByDistro, s.TotalEvents), curFilter, "distro")},
		{ID: "desktop", Title: "Desktop", ColName: "Desktop", Rows: withRowFilters(sortedRows(s.ByDesktop, s.TotalEvents), curFilter, "desktop")},
		{ID: "display-server", Title: "Display Server", ColName: "Display Server", Aliases: []string{"display_server"}, Rows: withRowFilters(sortedRows(s.ByDisplayServer, s.TotalEvents), curFilter, "display_server")},
		{ID: "init-system", Title: "Init System", ColName: "Init", Aliases: []string{"init"}, Rows: withRowFilters(sortedRows(s.ByInit, s.TotalEvents), curFilter, "init")},
		{ID: "virtualization", Title: "Virtualization", ColName: "Virt", Aliases: []string{"virt"}, Rows: withRowFilters(sortedRows(s.ByVirt, s.TotalEvents), curFilter, "virt")},
		{ID: "arch", Title: "Arch", ColName: "Arch", Rows: withRowFilters(sortedRows(s.ByArch, s.TotalEvents), curFilter, "arch")},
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

	topRemasterItems := make([]HTMLTopRemasterItem, 0, len(s.TopRemasters))
	for _, tr := range s.TopRemasters {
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
		topRemasterItems = append(topRemasterItems, HTMLTopRemasterItem{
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
			Installs:         tr.Installs,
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

	data := HTMLSummaryView{
		CSS:                template.CSS(embeddedCSS),
		LatestVersion:      latestVer,
		LatestDownloads:    latestDownloads,
		HasLatestDownloads: hasLatestDownloads,
		LatestReleaseURL:   template.URL(defaultGitHubLatestReleasePageURL),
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
		Tables:            tables,
		Authors:           authorItems,
		Artisans:          authorItems,
		WeeklyGrowth:      weeklyItems,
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
