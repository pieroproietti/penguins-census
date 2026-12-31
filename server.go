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
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/oschwald/maxminddb-golang"
)

const (
	defaultQueryCacheTTL = 5 * time.Minute
	maxQueryCacheEntries = 512
	cacheControlPublic   = "public, max-age=300"
)

type cachedResponse struct {
	body         []byte
	contentType  string
	etag         string
	lastModified string
	createdAt    time.Time
	expiresAt    time.Time
	version      uint64
}

type CensusServer struct {
	mu             sync.RWMutex
	fileMu         sync.Mutex
	recordsMu      sync.RWMutex
	profilesMu     sync.RWMutex
	cacheMu        sync.RWMutex
	dataPath       string
	mmdbPath       string
	mmdb           *maxminddb.Reader
	communityDir   string
	githubAuth     *GitHubAuthConfig
	gravatarClient *GravatarClient
	releaseClient  *ReleaseClient
	basketTracker  *BasketTracker

	records      []indexedCensusRecord
	lastModified time.Time
	loadErr      error

	activeProfiles []CommunityProfile
	profilesErr    error

	queryCache    map[string]cachedResponse
	queryCacheTTL time.Duration
	cacheVersion  uint64
}

func NewCensusServer(dataPath, mmdbPath string) *CensusServer {
	commDir := ""
	baseDir := ""
	if dataPath != "" {
		fi, err := os.Stat(dataPath)
		if err == nil && fi.IsDir() {
			baseDir = dataPath
		} else {
			baseDir = filepath.Dir(dataPath)
		}
		commDir = filepath.Join(baseDir, "community")
	}
	var basketTracker *BasketTracker
	if baseDir != "" {
		basketTracker = NewBasketTracker(
			filepath.Join(baseDir, "downloads.json"),
			filepath.Join(baseDir, "basket.log"),
			"",
		)
	}
	var ghAuth *GitHubAuthConfig
	ghClientID := strings.TrimSpace(os.Getenv("GITHUB_CLIENT_ID"))
	ghClientSecret := strings.TrimSpace(os.Getenv("GITHUB_CLIENT_SECRET"))
	if ghClientID != "" && ghClientSecret != "" {
		ghAuth = &GitHubAuthConfig{
			ClientID:     ghClientID,
			ClientSecret: ghClientSecret,
			AuthURL:      "https://github.com/login/oauth/authorize",
			TokenURL:     "https://github.com/login/oauth/access_token",
			UserAPIURL:   "https://api.github.com/user",
		}
	}
	s := &CensusServer{
		dataPath:       dataPath,
		mmdbPath:       mmdbPath,
		communityDir:   commDir,
		githubAuth:     ghAuth,
		gravatarClient: NewGravatarClient(6 * time.Hour),
		releaseClient:  defaultReleaseClient,
		basketTracker:  basketTracker,
		queryCache:     make(map[string]cachedResponse),
		queryCacheTTL:  defaultQueryCacheTTL,
		cacheVersion:   1,
	}
	if mmdbPath != "" {
		if reader, err := maxminddb.Open(mmdbPath); err == nil {
			s.mmdb = reader
		}
	}
	_ = s.Reload()
	return s
}

// Reload reloads census records and active community profiles from disk into memory
// and invalidates the GET query response cache.
func (s *CensusServer) Reload() error {
	records, lastMod, err := loadIndexedRecordsFromDisk(s.dataPath)
	s.recordsMu.Lock()
	s.records = records
	s.lastModified = lastMod.UTC()
	s.loadErr = err
	s.recordsMu.Unlock()

	s.refreshCommunityCache()
	return err
}

func (s *CensusServer) refreshCommunityCache() {
	commDir := s.getCommunityDir()
	profiles, err := loadActiveCommunityProfilesFromDisk(commDir)
	s.profilesMu.Lock()
	s.activeProfiles = profiles
	s.profilesErr = err
	s.profilesMu.Unlock()
	s.invalidateQueryCache()
}

func (s *CensusServer) snapshotRecords() []indexedCensusRecord {
	s.recordsMu.RLock()
	records := s.records
	s.recordsMu.RUnlock()
	return records
}

func (s *CensusServer) snapshotActiveProfiles() ([]CommunityProfile, error) {
	s.profilesMu.RLock()
	profiles := s.activeProfiles
	err := s.profilesErr
	s.profilesMu.RUnlock()
	return profiles, err
}

func (s *CensusServer) invalidateQueryCache() {
	s.cacheMu.Lock()
	s.cacheVersion++
	clear(s.queryCache)
	s.cacheMu.Unlock()
}

func (s *CensusServer) currentCacheVersion() uint64 {
	s.cacheMu.RLock()
	v := s.cacheVersion
	s.cacheMu.RUnlock()
	return v
}

func (s *CensusServer) SetQueryCacheTTL(ttl time.Duration) {
	s.cacheMu.Lock()
	if ttl <= 0 {
		ttl = defaultQueryCacheTTL
	}
	s.queryCacheTTL = ttl
	s.cacheVersion++
	clear(s.queryCache)
	s.cacheMu.Unlock()
}

func (s *CensusServer) SetGravatarBaseURL(url string) {
	s.mu.Lock()
	if s.gravatarClient != nil {
		s.gravatarClient.SetBaseURL(url)
	}
	s.mu.Unlock()
	s.invalidateQueryCache()
}

func (s *CensusServer) SetGravatarClient(client *http.Client) {
	s.mu.Lock()
	if s.gravatarClient != nil {
		s.gravatarClient.SetHTTPClient(client)
	}
	s.mu.Unlock()
	s.invalidateQueryCache()
}

func (s *CensusServer) ensureDedicatedReleaseClientLocked() {
	if s.releaseClient == nil || s.releaseClient == defaultReleaseClient {
		s.releaseClient = NewReleaseClient(30 * time.Minute)
	}
}

func (s *CensusServer) SetReleaseAPIURL(url string) {
	s.mu.Lock()
	s.ensureDedicatedReleaseClientLocked()
	s.releaseClient.SetAPIURL(url)
	s.mu.Unlock()
	s.invalidateQueryCache()
}

func (s *CensusServer) SetReleaseClient(client *http.Client) {
	s.mu.Lock()
	s.ensureDedicatedReleaseClientLocked()
	s.releaseClient.SetHTTPClient(client)
	s.mu.Unlock()
	s.invalidateQueryCache()
}

func (s *CensusServer) SetCachedLatestVersion(version string) {
	s.mu.Lock()
	s.ensureDedicatedReleaseClientLocked()
	s.releaseClient.SetCached(version)
	s.mu.Unlock()
	s.invalidateQueryCache()
}

func (s *CensusServer) ensureBasketTrackerLocked() {
	if s.basketTracker != nil {
		return
	}
	baseDir := filepath.Dir(s.getCommunityDir())
	if baseDir != "" && baseDir != "." {
		s.basketTracker = NewBasketTracker(
			filepath.Join(baseDir, "downloads.json"),
			filepath.Join(baseDir, "basket.log"),
			"",
		)
	} else {
		s.basketTracker = NewBasketTracker("", "", "")
	}
}

func (s *CensusServer) SetBasketDir(dir string) {
	s.mu.Lock()
	s.ensureBasketTrackerLocked()
	s.basketTracker.SetBasketDir(dir)
	s.mu.Unlock()
	s.invalidateQueryCache()
}

func (s *CensusServer) SetBasketLogPath(logPath string) {
	s.mu.Lock()
	s.ensureBasketTrackerLocked()
	s.basketTracker.SetLogPath(logPath)
	s.mu.Unlock()
	s.invalidateQueryCache()
}

func (s *CensusServer) SetBasketScanTTL(ttl time.Duration) {
	s.mu.Lock()
	s.ensureBasketTrackerLocked()
	s.basketTracker.SetScanTTL(ttl)
	s.mu.Unlock()
	s.invalidateQueryCache()
}

func (s *CensusServer) ImportApacheLogs(logPaths []string) (BasketImportReport, error) {
	s.mu.Lock()
	s.ensureBasketTrackerLocked()
	bt := s.basketTracker
	s.mu.Unlock()

	rep, err := bt.ImportApacheLogs(logPaths)
	s.invalidateQueryCache()
	return rep, err
}

func (s *CensusServer) BasketStats(latestVersion string) BasketStats {
	s.mu.RLock()
	bt := s.basketTracker
	s.mu.RUnlock()
	if bt == nil {
		return BasketStats{}
	}
	return bt.Stats(latestVersion)
}

func (s *CensusServer) SetCommunityDir(dir string) {
	s.communityDir = dir
	s.refreshCommunityCache()
}

func (s *CensusServer) getCommunityDir() string {
	if s.communityDir != "" {
		return s.communityDir
	}
	if s.dataPath != "" {
		fi, err := os.Stat(s.dataPath)
		if err == nil && fi.IsDir() {
			return filepath.Join(s.dataPath, "community")
		}
		return filepath.Join(filepath.Dir(s.dataPath), "community")
	}
	return "/var/lib/penguins-census/community"
}

func (s *CensusServer) Close() error {
	if s.mmdb != nil {
		return s.mmdb.Close()
	}
	return nil
}

// resolveCountry extracts the client IP from X-Real-IP (or X-Forwarded-For fallback)
// strictly in memory to resolve a 2-letter ISO country code, then discards the IP.
func (s *CensusServer) resolveCountry(r *http.Request) string {
	rawIP := strings.TrimSpace(r.Header.Get("X-Real-IP"))
	if rawIP == "" {
		xff := r.Header.Get("X-Forwarded-For")
		if xff != "" {
			parts := strings.Split(xff, ",")
			rawIP = strings.TrimSpace(parts[0])
		}
	}
	if rawIP == "" {
		return "XX"
	}

	if host, _, err := net.SplitHostPort(rawIP); err == nil {
		rawIP = host
	}

	ip := net.ParseIP(rawIP)
	rawIP = "" // discard raw string immediately
	if ip == nil {
		return "XX"
	}

	reader := s.mmdb
	if reader == nil && s.mmdbPath != "" {
		if opened, err := maxminddb.Open(s.mmdbPath); err == nil {
			defer opened.Close()
			reader = opened
		}
	}
	if reader == nil {
		return "XX"
	}

	var rec mmdbCountryRecord
	if err := reader.Lookup(ip, &rec); err != nil || len(rec.Country.ISOCode) != 2 {
		return "XX"
	}
	return strings.ToUpper(rec.Country.ISOCode)
}

func (s *CensusServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/auth/github" || strings.HasPrefix(r.URL.Path, "/auth/github/") {
		s.handleGitHubAuth(w, r)
		return
	}

	if r.URL.Path == "/api/census" {
		switch r.Method {
		case http.MethodPost:
			s.handlePost(w, r)
		case http.MethodGet:
			s.handleGet(w, r)
		default:
			w.Header().Set("Allow", "GET, POST")
			http.Error(w, `{"error":"method not allowed"}`, http.StatusMethodNotAllowed)
		}
		return
	}

	if r.URL.Path == "/api/community" || strings.HasPrefix(r.URL.Path, "/api/community/") ||
		r.URL.Path == "/community" || strings.HasPrefix(r.URL.Path, "/community/") {
		s.handleCommunity(w, r)
		return
	}

	http.NotFound(w, r)
}

func (s *CensusServer) handlePost(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	defer r.Body.Close()

	var rec CensusRecord
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(&rec); err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"invalid JSON payload"}`))
		return
	}

	rec.UUID = strings.TrimSpace(rec.UUID)
	if rec.UUID == "" {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"uuid is required"}`))
		return
	}

	if rec.Action != "remaster" && rec.Action != "sysinstall" {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"action must be remaster or sysinstall"}`))
		return
	}

	now := time.Now().UTC()
	rec.Timestamp = now.Format(time.RFC3339)
	rec.Country = s.resolveCountry(r)

	// Verify author token if present
	rawToken := extractAuthorToken(r)
	if rawToken != "" {
		s.mu.RLock()
		profile, err := s.findProfileByToken(rawToken)
		s.mu.RUnlock()
		if err == nil && profile != nil {
			rec.AuthorID = profile.GetID()
			rec.ArtisanID = profile.GetID()
		} else {
			rec.AuthorID = ""
			rec.ArtisanID = ""
		}
	} else {
		rec.AuthorID = ""
		rec.ArtisanID = ""
	}

	line, err := json.Marshal(rec)
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":"failed to serialize record"}`))
		return
	}
	line = append(line, '\n')

	indexed := newIndexedCensusRecord(rec)

	// Persist synchronously to disk FIRST (single source of truth),
	// and update in-memory slice under Lock() ONLY if disk write + fsync succeed.
	s.fileMu.Lock()
	err = s.appendLine(line)
	if err == nil {
		s.recordsMu.Lock()
		s.records = append(s.records, indexed)
		s.lastModified = now
		s.loadErr = nil
		s.recordsMu.Unlock()
		s.invalidateQueryCache()
	}
	s.fileMu.Unlock()

	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":"failed to persist record"}`))
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{"status":"ok"}`))
}


func extractAuthorToken(r *http.Request) string {
	rawToken := strings.TrimSpace(r.Header.Get("X-Eggs-Author-Token"))
	if rawToken != "" {
		return rawToken
	}
	// Fallback to legacy artisan header
	rawToken = strings.TrimSpace(r.Header.Get("X-Eggs-Artisan-Token"))
	if rawToken != "" {
		return rawToken
	}
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if strings.HasPrefix(strings.ToLower(auth), "bearer ") {
		return strings.TrimSpace(auth[7:])
	}
	return ""
}

// Deprecated alias
func extractArtisanToken(r *http.Request) string {
	return extractAuthorToken(r)
}

func isValidUUID(u string) bool {
	u = strings.TrimSpace(u)
	if u == "" || len(u) > 64 {
		return false
	}
	if strings.Contains(u, "/") || strings.Contains(u, "\\") || strings.Contains(u, "..") {
		return false
	}
	return uuidSafePattern.MatchString(u)
}

func hasEmailString(val string) bool {
	trimmed := strings.TrimSpace(val)
	if trimmed == "" {
		return false
	}
	// Fediverse handles like @user@instance.social are valid handles, not emails
	if strings.HasPrefix(trimmed, "@") && strings.Count(trimmed, "@") >= 2 {
		return false
	}
	if strings.HasPrefix(strings.ToLower(trimmed), "mailto:") {
		return true
	}
	return emailForbiddenPattern.MatchString(trimmed)
}

func containsEmailInPayload(data interface{}) bool {
	switch v := data.(type) {
	case string:
		return hasEmailString(v)
	case map[string]interface{}:
		for k, val := range v {
			if strings.EqualFold(k, "email") {
				if s, ok := val.(string); ok && strings.TrimSpace(s) != "" {
					return true
				}
				if val != nil && val != false {
					return true
				}
			}
			if containsEmailInPayload(val) {
				return true
			}
		}
	case []interface{}:
		for _, item := range v {
			if containsEmailInPayload(item) {
				return true
			}
		}
	}
	return false
}


func (s *CensusServer) handleCommunity(w http.ResponseWriter, r *http.Request) {
	subpath := strings.TrimPrefix(r.URL.Path, "/api/community")
	subpath = strings.TrimPrefix(subpath, "/community")
	subpath = strings.TrimPrefix(subpath, "/")
	subpath = strings.TrimSuffix(subpath, "/")
	subpath = strings.TrimSuffix(subpath, ".json")

	if subpath == "" {
		switch r.Method {
		case http.MethodPost, http.MethodPut:
			s.handleSaveCommunityProfile(w, r, "")
		case http.MethodGet:
			s.handleListCommunityProfiles(w, r)
		default:
			w.Header().Set("Allow", "GET, POST, PUT")
			http.Error(w, `{"error":"method not allowed"}`, http.StatusMethodNotAllowed)
		}
		return
	}

	if subpath == "me" {
		if r.Method == http.MethodGet {
			s.handleCommunityMe(w, r)
		} else {
			w.Header().Set("Allow", "GET")
			http.Error(w, `{"error":"method not allowed"}`, http.StatusMethodNotAllowed)
		}
		return
	}

	targetUUID := subpath
	if !isValidUUID(targetUUID) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"invalid uuid format in URL"}`))
		return
	}

	switch r.Method {
	case http.MethodPut, http.MethodPost:
		s.handleSaveCommunityProfile(w, r, targetUUID)
	case http.MethodGet:
		s.handleGetCommunityProfile(w, r, targetUUID)
	case http.MethodDelete:
		s.handleDeleteCommunityProfile(w, r, targetUUID)
	default:
		w.Header().Set("Allow", "GET, POST, PUT, DELETE")
		http.Error(w, `{"error":"method not allowed"}`, http.StatusMethodNotAllowed)
	}
}

func (s *CensusServer) handleSaveCommunityProfile(w http.ResponseWriter, r *http.Request, pathID string) {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	defer r.Body.Close()

	bodyBytes, err := io.ReadAll(r.Body)
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"failed to read request body or body too large"}`))
		return
	}

	var raw rawCommunityPayload
	if len(bodyBytes) > 0 {
		if err := json.Unmarshal(bodyBytes, &raw); err != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"invalid JSON structure"}`))
			return
		}
	}

	authorID := strings.TrimSpace(raw.AuthorID)
	if authorID == "" && pathID != "" {
		authorID = pathID
	}
	if authorID == "" && strings.TrimSpace(raw.Email) != "" {
		authorID = ComputeAuthorID(raw.Email)
	}
	if authorID == "" && strings.TrimSpace(raw.UUID) != "" && pathID == "" {
		authorID = strings.TrimSpace(raw.UUID)
	}

	if pathID != "" && authorID != "" && !strings.EqualFold(pathID, authorID) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"author_id in path does not match payload"}`))
		return
	}

	if !isValidUUID(authorID) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"valid author_id is required"}`))
		return
	}

	machineUUID := strings.TrimSpace(raw.UUID)
	if machineUUID != "" && !isValidUUID(machineUUID) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"invalid uuid format"}`))
		return
	}

	s.mu.Lock()
	existing, _ := s.getCommunityProfile(authorID)
	s.mu.Unlock()

	callerToken := extractAuthorToken(r)

	// Caso A: Primo avvio (TOFU - l'author_id non esiste ancora sul server)
	if existing == nil {
		rawToken, tokenHash, err := GenerateAuthorToken()
		if err != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":"failed to generate author token"}`))
			return
		}

		s.mu.Lock()
		if machineUUID != "" {
			_ = s.claimUUIDForAuthor(authorID, machineUUID)
		}

		claimed := []string{}
		if machineUUID != "" {
			claimed = append(claimed, machineUUID)
		}

		enabled := true
		if raw.Enabled != nil {
			enabled = *raw.Enabled
		}

		now := time.Now().UTC().Format(time.RFC3339)
		profile := CommunityProfile{
			AuthorID:     authorID,
			TokenHash:    tokenHash,
			ClaimedUUIDs: claimed,
			Enabled:      enabled,
			CreatedAt:    now,
			UpdatedAt:    now,
		}

		err = s.saveCommunityProfile(profile)
		s.mu.Unlock()

		if err != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":"failed to save community profile"}`))
			return
		}

		respMap := map[string]string{
			"status":        "ok",
			"author_id":     authorID,
			"uuid":          authorID,
			"author_token":  rawToken,
			"artisan_token": rawToken, // backwards compatibility
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		respBytes, _ := json.Marshal(respMap)
		_, _ = w.Write(respBytes)
		return
	}

	// Caso B: Autore già esistente
	if callerToken == "" {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"unauthorized: author token required"}`))
		return
	}
	callerHash := HashAuthorToken(callerToken)
	if subtle.ConstantTimeCompare([]byte(existing.TokenHash), []byte(callerHash)) != 1 {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"unauthorized: invalid author token"}`))
		return
	}

	s.mu.Lock()
	if machineUUID != "" {
		_ = s.claimUUIDForAuthor(authorID, machineUUID)
		found := false
		for _, u := range existing.ClaimedUUIDs {
			if strings.EqualFold(u, machineUUID) {
				found = true
				break
			}
		}
		if !found {
			existing.ClaimedUUIDs = append(existing.ClaimedUUIDs, machineUUID)
		}
	}

	enabled := true
	if raw.Enabled != nil {
		enabled = *raw.Enabled
	}
	existing.Enabled = enabled
	existing.UpdatedAt = time.Now().UTC().Format(time.RFC3339)

	err = s.saveCommunityProfile(*existing)
	s.mu.Unlock()

	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":"failed to save community profile"}`))
		return
	}

	respMap := map[string]string{
		"status":    "ok",
		"author_id": authorID,
		"uuid":      authorID,
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	respBytes, _ := json.Marshal(respMap)
	_, _ = w.Write(respBytes)
}

func (s *CensusServer) handleGetCommunityProfile(w http.ResponseWriter, r *http.Request, authorID string) {
	s.mu.RLock()
	profile, err := s.getCommunityProfile(authorID)
	dataPath := s.dataPath
	s.mu.RUnlock()

	if err != nil || profile == nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":"community profile not found"}`))
		return
	}

	enriched := s.enrichSingleProfile(*profile, dataPath)

	resp, err := json.MarshalIndent(enriched, "", "  ")
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":"failed to serialize profile"}`))
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(resp)
}

func (s *CensusServer) handleListCommunityProfiles(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	gClient := s.gravatarClient
	s.mu.RUnlock()

	profiles, err := s.snapshotActiveProfiles()
	if err != nil && !os.IsNotExist(err) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":"failed to list community profiles"}`))
		return
	}

	records := s.snapshotRecords()
	authors := enrichAuthorsFromIndexedRecords(records, profiles, gClient)

	format := negotiateFormat(r)
	switch format {
	case "html":
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(renderCommunityHTML(authors, s.IsGitHubAuthEnabled())))
	case "txt":
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(renderCommunityText(authors)))
	default:
		type listResponse struct {
			Total    int             `json:"total"`
			Profiles []AuthorProfile `json:"profiles"`
		}
		writePrettyJSON(w, listResponse{
			Total:    len(authors),
			Profiles: authors,
		})
	}
}

func (s *CensusServer) handleDeleteCommunityProfile(w http.ResponseWriter, r *http.Request, authorID string) {
	s.mu.Lock()
	existing, err := s.getCommunityProfile(authorID)
	s.mu.Unlock()

	if err != nil || existing == nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":"community profile not found"}`))
		return
	}

	callerToken := extractAuthorToken(r)
	if callerToken == "" {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"unauthorized: author token required"}`))
		return
	}
	callerHash := HashAuthorToken(callerToken)
	if subtle.ConstantTimeCompare([]byte(existing.TokenHash), []byte(callerHash)) != 1 {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"unauthorized: invalid author token"}`))
		return
	}

	// Read optional body to check if a specific machine UUID is being dissociated
	var delPayload struct {
		AuthorID string `json:"author_id"`
		UUID     string `json:"uuid"`
	}
	if r.Body != nil {
		bodyBytes, _ := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
		_ = json.Unmarshal(bodyBytes, &delPayload)
	}

	uuidToDissociate := strings.TrimSpace(delPayload.UUID)

	s.mu.Lock()
	defer s.mu.Unlock()

	if uuidToDissociate != "" {
		newClaimed := make([]string, 0, len(existing.ClaimedUUIDs))
		for _, u := range existing.ClaimedUUIDs {
			if !strings.EqualFold(u, uuidToDissociate) {
				newClaimed = append(newClaimed, u)
			}
		}
		if len(newClaimed) == 0 {
			_ = s.deleteCommunityProfile(existing.GetID())
		} else {
			existing.ClaimedUUIDs = newClaimed
			existing.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
			_ = s.saveCommunityProfile(*existing)
		}
	} else {
		_ = s.deleteCommunityProfile(existing.GetID())
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{"status":"ok"}`))
}

func (s *CensusServer) handleCommunityMe(w http.ResponseWriter, r *http.Request) {
	token := extractAuthorToken(r)
	if token == "" {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"unauthorized: author token required"}`))
		return
	}

	s.mu.Lock()
	profile, err := s.findProfileByToken(token)
	s.mu.Unlock()

	if err != nil || profile == nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"unauthorized: invalid author token"}`))
		return
	}

	safe := *profile
	safe.TokenHash = ""

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(safe)
}


func firstNonEmptyTrimmed(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func parseCensusFilter(r *http.Request) CensusFilter {
	q := r.URL.Query()
	return CensusFilter{
		Country:       strings.TrimSpace(q.Get("country")),
		Distro:        strings.TrimSpace(q.Get("distro")),
		Desktop:       strings.TrimSpace(q.Get("desktop")),
		DisplayServer: firstNonEmptyTrimmed(q.Get("display_server"), q.Get("display-server"), q.Get("display")),
		Version:       firstNonEmptyTrimmed(q.Get("version"), q.Get("eggs_version"), q.Get("eggs-version")),
		Init:          firstNonEmptyTrimmed(q.Get("init"), q.Get("init_system"), q.Get("init-system")),
		Virt:          firstNonEmptyTrimmed(q.Get("virt"), q.Get("virtualization")),
		Arch:          strings.TrimSpace(q.Get("arch")),
	}
}

func buildQueryCacheKey(filter CensusFilter, format string) string {
	vals := make(url.Values, 9)
	vals.Set("format", format)
	if filter.Arch != "" {
		vals.Set("arch", filter.Arch)
	}
	if filter.Country != "" {
		vals.Set("country", filter.Country)
	}
	if filter.Desktop != "" {
		vals.Set("desktop", filter.Desktop)
	}
	if filter.DisplayServer != "" {
		vals.Set("display_server", filter.DisplayServer)
	}
	if filter.Distro != "" {
		vals.Set("distro", filter.Distro)
	}
	if filter.Init != "" {
		vals.Set("init", filter.Init)
	}
	if filter.Version != "" {
		vals.Set("version", filter.Version)
	}
	if filter.Virt != "" {
		vals.Set("virt", filter.Virt)
	}
	return vals.Encode()
}

func computeETag(body []byte) string {
	sum := sha256.Sum256(body)
	return `"` + hex.EncodeToString(sum[:16]) + `"`
}

func etagMatches(ifNoneMatch, etag string) bool {
	ifNoneMatch = strings.TrimSpace(ifNoneMatch)
	if ifNoneMatch == "" || etag == "" {
		return false
	}
	if ifNoneMatch == "*" {
		return true
	}
	for _, part := range strings.Split(ifNoneMatch, ",") {
		cand := strings.TrimSpace(part)
		cand = strings.TrimPrefix(cand, "W/")
		if cand == etag {
			return true
		}
	}
	return false
}

func sameUTCDay(a, b time.Time) bool {
	ay, am, ad := a.UTC().Date()
	by, bm, bd := b.UTC().Date()
	return ay == by && am == bm && ad == bd
}

func (s *CensusServer) getCachedQueryResponse(key string, now time.Time) (cachedResponse, bool) {
	s.cacheMu.RLock()
	entry, ok := s.queryCache[key]
	curVer := s.cacheVersion
	s.cacheMu.RUnlock()
	if !ok || entry.version != curVer || !now.Before(entry.expiresAt) || !sameUTCDay(entry.createdAt, now) {
		return cachedResponse{}, false
	}
	return entry, true
}

func (s *CensusServer) putCachedQueryResponse(key string, entry cachedResponse, expectedVer uint64) {
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()

	if s.cacheVersion != expectedVer {
		return
	}
	now := entry.createdAt
	ttl := s.queryCacheTTL
	if ttl <= 0 {
		ttl = defaultQueryCacheTTL
	}
	entry.expiresAt = now.Add(ttl)
	entry.version = expectedVer

	if _, exists := s.queryCache[key]; !exists && len(s.queryCache) >= maxQueryCacheEntries {
		// 1. Evict any expired entries first
		for k, v := range s.queryCache {
			if !now.Before(v.expiresAt) || v.version != s.cacheVersion {
				delete(s.queryCache, k)
			}
		}
		// 2. If still at capacity, evict the oldest entry
		if len(s.queryCache) >= maxQueryCacheEntries {
			var oldestKey string
			var oldestTime time.Time
			first := true
			for k, v := range s.queryCache {
				if first || v.createdAt.Before(oldestTime) {
					oldestKey = k
					oldestTime = v.createdAt
					first = false
				}
			}
			if !first {
				delete(s.queryCache, oldestKey)
			}
		}
	}

	s.queryCache[key] = entry
}

func renderSummaryBytes(summary CensusSummary, format string) ([]byte, string, error) {
	switch format {
	case "txt":
		return []byte(renderTextSummary(summary)), "text/plain; charset=utf-8", nil
	case "html":
		return []byte(renderHTMLSummary(summary)), "text/html; charset=utf-8", nil
	default:
		out, err := json.MarshalIndent(summary, "", "  ")
		if err != nil {
			return nil, "", err
		}
		out = append(out, '\n')
		return out, "application/json", nil
	}
}

func writeCachedCensusResponse(w http.ResponseWriter, r *http.Request, entry cachedResponse) {
	h := w.Header()
	h.Set("Content-Type", entry.contentType)
	h.Set("Cache-Control", cacheControlPublic)
	if entry.etag != "" {
		h.Set("ETag", entry.etag)
	}
	if entry.lastModified != "" {
		h.Set("Last-Modified", entry.lastModified)
	}
	h.Set("Vary", "Accept")

	if entry.etag != "" && etagMatches(r.Header.Get("If-None-Match"), entry.etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}

	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(entry.body)
}

func (s *CensusServer) handleGet(w http.ResponseWriter, r *http.Request) {
	filter := parseCensusFilter(r)
	format := negotiateFormat(r)
	cacheKey := buildQueryCacheKey(filter, format)
	now := time.Now()

	s.mu.RLock()
	bTracker := s.basketTracker
	s.mu.RUnlock()
	if bTracker != nil && bTracker.Sync() {
		s.invalidateQueryCache()
	}

	if entry, ok := s.getCachedQueryResponse(cacheKey, now); ok {
		writeCachedCensusResponse(w, r, entry)
		return
	}

	verBefore := s.currentCacheVersion()

	// Hold RLock() only for the minimum time needed to snapshot slice headers & metadata.
	s.recordsMu.RLock()
	records := s.records
	lastMod := s.lastModified
	loadErr := s.loadErr
	s.recordsMu.RUnlock()

	if loadErr != nil && !os.IsNotExist(loadErr) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":"failed to read census data"}`))
		return
	}

	profiles, _ := s.snapshotActiveProfiles()

	s.mu.RLock()
	gClient := s.gravatarClient
	rClient := s.releaseClient
	bTracker = s.basketTracker
	s.mu.RUnlock()

	summary := summarizeIndexedRecordsAt(records, profiles, gClient, filter, now.UTC())

	if rClient != nil {
		if info := rClient.LatestRelease(); info.Version != "" {
			summary.LatestVersion = info.Version
			summary.LatestDownloads = info.Downloads
			summary.HasLatestDownloads = info.HasDownloads
		}
	}

	if bTracker != nil {
		effectiveVer := summary.LatestVersion
		if effectiveVer == "" {
			effectiveVer = latestReleaseFromVersions(summary.ByVersion)
		}
		bStats := bTracker.Stats(effectiveVer)
		summary.PackagesDownloads = bStats.PackagesDownloads
		summary.HasPackagesDownloads = bStats.HasPackagesDownloads
		summary.NakedDownloads = bStats.NakedDownloads
		summary.HasNakedDownloads = bStats.HasNakedDownloads
		if summary.LatestVersion == "" && bStats.PackagesVersion != "" {
			summary.LatestVersion = bStats.PackagesVersion
		}
	}

	body, contentType, err := renderSummaryBytes(summary, format)
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":"failed to encode summary"}`))
		return
	}

	if lastMod.IsZero() {
		lastMod = now.UTC()
	}
	entry := cachedResponse{
		body:         body,
		contentType:  contentType,
		etag:         computeETag(body),
		lastModified: lastMod.UTC().Truncate(time.Second).Format(http.TimeFormat),
		createdAt:    now,
	}
	s.putCachedQueryResponse(cacheKey, entry, verBefore)
	writeCachedCensusResponse(w, r, entry)
}

func negotiateFormat(r *http.Request) string {
	format := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format")))
	switch format {
	case "json":
		return "json"
	case "txt", "text", "md", "markdown":
		return "txt"
	case "html":
		return "html"
	}

	accept := strings.ToLower(r.Header.Get("Accept"))
	if strings.Contains(accept, "application/json") {
		return "json"
	}
	if strings.Contains(accept, "text/html") {
		return "html"
	}
	if strings.Contains(accept, "text/plain") {
		return "txt"
	}

	ua := strings.ToLower(strings.TrimSpace(r.Header.Get("User-Agent")))
	if strings.HasPrefix(ua, "curl/") {
		return "txt"
	}

	return "json"
}

func respondSummary(w http.ResponseWriter, r *http.Request, summary CensusSummary) {
	switch negotiateFormat(r) {
	case "txt":
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(renderTextSummary(summary)))
	case "html":
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(renderHTMLSummary(summary)))
	default:
		writePrettyJSON(w, summary)
	}
}


