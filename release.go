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
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	defaultGitHubReleaseAPIURL        = "https://api.github.com/repos/pieroproietti/penguins-eggs/releases/latest"
	defaultGitHubLatestReleasePageURL = "https://github.com/pieroproietti/penguins-eggs/releases/latest"
	defaultSourceForgeDownloadURL     = "https://sourceforge.net/projects/penguins-eggs/files/latest/download"
)

var (
	// Matches official release/package versions (e.g. v26.12.7, v26.12.7-4, 10.1.0),
	// excluding git-describe snapshots (-g<hex>), dev suffixes, and 4-digit build timestamps.
	cleanReleaseTagPattern = regexp.MustCompile(`^[vV]?\d+\.\d+\.\d+(?:-\d{1,2})?$`)
	looseSemverTagPattern  = regexp.MustCompile(`^[vV]?\d+\.\d+\.\d+`)
	gitDescribePattern     = regexp.MustCompile(`-g[0-9a-fA-F]{6,}`)
)

func normalizeVersionTag(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return ""
	}
	if strings.HasPrefix(v, "V") {
		return "v" + v[1:]
	}
	if v[0] >= '0' && v[0] <= '9' {
		return "v" + v
	}
	return v
}

// latestReleaseFromVersions extracts the highest valid release version from
// recorded census telemetry versions as an offline fallback when the GitHub
// Releases API is unreachable.
func latestReleaseFromVersions(byVersion map[string]int) string {
	if len(byVersion) == 0 {
		return ""
	}

	bestClean := ""
	for raw := range byVersion {
		v := strings.TrimSpace(raw)
		if !cleanReleaseTagPattern.MatchString(v) {
			continue
		}
		if bestClean == "" || compareVersions(v, bestClean) > 0 {
			bestClean = v
		}
	}
	if bestClean != "" {
		return normalizeVersionTag(bestClean)
	}

	bestLoose := ""
	for raw := range byVersion {
		v := strings.TrimSpace(raw)
		if !looseSemverTagPattern.MatchString(v) || gitDescribePattern.MatchString(v) {
			continue
		}
		if bestLoose == "" || compareVersions(v, bestLoose) > 0 {
			bestLoose = v
		}
	}
	if bestLoose != "" {
		return normalizeVersionTag(bestLoose)
	}

	return ""
}

type ReleaseClient struct {
	mu              sync.RWMutex
	cachedVersion   string
	lastGoodVersion string
	cachedAt        time.Time
	hasAttempted    bool
	lastSucceeded   bool
	ttl             time.Duration
	retryTTL        time.Duration
	httpClient      *http.Client
	apiURL          string
}

var defaultReleaseClient = NewReleaseClient(30 * time.Minute)

func NewReleaseClient(ttl time.Duration) *ReleaseClient {
	if ttl <= 0 {
		ttl = 30 * time.Minute
	}
	retryTTL := 2 * time.Minute
	if ttl < retryTTL {
		retryTTL = ttl
	}
	return &ReleaseClient{
		ttl:      ttl,
		retryTTL: retryTTL,
		httpClient: &http.Client{
			Timeout: 3 * time.Second,
		},
		apiURL: defaultGitHubReleaseAPIURL,
	}
}

func (rc *ReleaseClient) SetAPIURL(url string) {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	rc.apiURL = strings.TrimSpace(url)
	rc.hasAttempted = false
}

func (rc *ReleaseClient) SetHTTPClient(client *http.Client) {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	rc.httpClient = client
}

func (rc *ReleaseClient) SetCached(version string) {
	norm := normalizeVersionTag(version)
	rc.mu.Lock()
	defer rc.mu.Unlock()
	rc.cachedVersion = norm
	if norm != "" {
		rc.lastGoodVersion = norm
	}
	rc.cachedAt = time.Now()
	rc.hasAttempted = true
	rc.lastSucceeded = true
}

func (rc *ReleaseClient) LatestVersion() string {
	rc.mu.RLock()
	hasAttempted := rc.hasAttempted
	lastSucceeded := rc.lastSucceeded
	cachedAt := rc.cachedAt
	cachedVersion := rc.cachedVersion
	apiURL := rc.apiURL
	client := rc.httpClient
	ttl := rc.ttl
	retryTTL := rc.retryTTL
	rc.mu.RUnlock()

	if hasAttempted {
		effectiveTTL := retryTTL
		if lastSucceeded {
			effectiveTTL = ttl
		}
		if time.Since(cachedAt) < effectiveTTL {
			return cachedVersion
		}
	}

	if apiURL == "" || client == nil {
		return cachedVersion
	}

	resolved := ""
	req, err := http.NewRequest(http.MethodGet, apiURL, nil)
	if err == nil {
		req.Header.Set("Accept", "application/vnd.github+json")
		req.Header.Set("User-Agent", "penguins-census/1.0")
		resp, doErr := client.Do(req)
		if doErr == nil {
			defer resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				var ghResp struct {
					TagName string `json:"tag_name"`
					Name    string `json:"name"`
				}
				if jsonErr := json.NewDecoder(resp.Body).Decode(&ghResp); jsonErr == nil {
					candidate := strings.TrimSpace(ghResp.TagName)
					if candidate == "" {
						candidate = strings.TrimSpace(ghResp.Name)
					}
					if candidate != "" {
						resolved = normalizeVersionTag(candidate)
					}
				}
			}
		}
	}

	rc.mu.Lock()
	rc.cachedAt = time.Now()
	rc.hasAttempted = true
	if resolved != "" {
		rc.cachedVersion = resolved
		rc.lastGoodVersion = resolved
		rc.lastSucceeded = true
	} else {
		rc.cachedVersion = rc.lastGoodVersion
		rc.lastSucceeded = false
	}
	out := rc.cachedVersion
	rc.mu.Unlock()

	return out
}
