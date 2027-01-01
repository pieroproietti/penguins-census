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
	"bufio"
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

func GenerateAuthorToken() (rawToken, tokenHash string, err error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", "", err
	}
	rawToken = "egg_pat_" + hex.EncodeToString(b)
	hash := sha256.Sum256([]byte(rawToken))
	tokenHash = hex.EncodeToString(hash[:])
	return rawToken, tokenHash, nil
}

// Deprecated alias
func GenerateArtisanToken() (rawToken, tokenHash string, err error) {
	return GenerateAuthorToken()
}

func HashAuthorToken(rawToken string) string {
	h := sha256.Sum256([]byte(rawToken))
	return hex.EncodeToString(h[:])
}

// Deprecated alias
func HashArtisanToken(rawToken string) string {
	return HashAuthorToken(rawToken)
}

func (s *CensusServer) findProfileByToken(rawToken string) (*CommunityProfile, error) {
	rawToken = strings.TrimSpace(rawToken)
	if rawToken == "" {
		return nil, fmt.Errorf("token is empty")
	}
	targetHash := HashAuthorToken(rawToken)

	profiles, err := s.listCommunityProfiles()
	if err != nil {
		return nil, err
	}

	for _, p := range profiles {
		if p.TokenHash != "" && subtle.ConstantTimeCompare([]byte(p.TokenHash), []byte(targetHash)) == 1 {
			if isCommunityProfileEnabled(p) {
				return &p, nil
			}
		}
	}
	return nil, fmt.Errorf("profile not found or disabled")
}

func (s *CensusServer) IssueAuthorToken(authorID string) (string, error) {
	authorID = strings.TrimSpace(authorID)
	if authorID == "" {
		return "", fmt.Errorf("author id cannot be empty")
	}

	rawToken, tokenHash, err := GenerateAuthorToken()
	if err != nil {
		return "", err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	p, _ := s.getCommunityProfile(authorID)
	now := time.Now().UTC().Format(time.RFC3339)
	if p == nil {
		p = &CommunityProfile{
			AuthorID:     authorID,
			TokenHash:    tokenHash,
			ClaimedUUIDs: []string{},
			Enabled:      true,
			CreatedAt:    now,
			UpdatedAt:    now,
		}
	} else {
		p.TokenHash = tokenHash
		p.UpdatedAt = now
	}

	if err := s.saveCommunityProfile(*p); err != nil {
		return "", err
	}
	return rawToken, nil
}

// Deprecated alias
func (s *CensusServer) IssueArtisanToken(artisanID string) (string, error) {
	return s.IssueAuthorToken(artisanID)
}

func (s *CensusServer) saveCommunityProfile(profile CommunityProfile) error {
	dir := s.getCommunityDir()
	if err := os.MkdirAll(dir, 0750); err != nil {
		return err
	}

	authorID := profile.GetID()
	if authorID == "" {
		return fmt.Errorf("author_id cannot be empty")
	}

	claimed := profile.ClaimedUUIDs
	if claimed == nil {
		claimed = []string{}
	}

	createdAt := profile.CreatedAt
	if createdAt == "" {
		createdAt = time.Now().UTC().Format(time.RFC3339)
	}
	updatedAt := profile.UpdatedAt
	if updatedAt == "" {
		updatedAt = createdAt
	}

	rec := CommunityProfile{
		AuthorID:     authorID,
		TokenHash:    profile.TokenHash,
		ClaimedUUIDs: claimed,
		Enabled:      profile.Enabled,
		CreatedAt:    createdAt,
		UpdatedAt:    updatedAt,
	}

	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')

	target := filepath.Join(dir, fmt.Sprintf("%s.json", authorID))
	tmpFile := target + ".tmp"

	if err := os.WriteFile(tmpFile, data, 0640); err != nil {
		return err
	}
	if err := os.Rename(tmpFile, target); err != nil {
		return err
	}
	s.refreshCommunityCache()
	return nil
}

func (s *CensusServer) claimUUIDForAuthor(authorID string, uuid string) error {
	dir := s.getCommunityDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") || strings.HasSuffix(entry.Name(), ".tmp") {
			continue
		}
		base := strings.TrimSuffix(entry.Name(), ".json")
		if strings.EqualFold(base, authorID) {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			continue
		}
		var p CommunityProfile
		if err := json.Unmarshal(data, &p); err != nil {
			continue
		}
		if strings.EqualFold(p.GetID(), authorID) {
			continue
		}

		changed := false
		newClaimed := make([]string, 0, len(p.ClaimedUUIDs))
		for _, u := range p.ClaimedUUIDs {
			if strings.EqualFold(u, uuid) {
				changed = true
			} else {
				newClaimed = append(newClaimed, u)
			}
		}
		if changed {
			p.ClaimedUUIDs = newClaimed
			p.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
			_ = s.saveCommunityProfile(p)
		}
	}
	return nil
}

func (s *CensusServer) getCommunityProfile(idOrAuthorID string) (*CommunityProfile, error) {
	dir := s.getCommunityDir()
	target := filepath.Join(dir, fmt.Sprintf("%s.json", idOrAuthorID))

	data, err := os.ReadFile(target)
	if err == nil {
		var p CommunityProfile
		if err := json.Unmarshal(data, &p); err == nil {
			if p.AuthorID == "" {
				p.AuthorID = idOrAuthorID
			}
			if p.ClaimedUUIDs == nil {
				p.ClaimedUUIDs = []string{}
			}
			return &p, nil
		}
	}

	// Fallback: search directory for profile where AuthorID == idOrAuthorID or ClaimedUUIDs contains it
	profiles, errList := s.listCommunityProfiles()
	if errList == nil {
		for _, p := range profiles {
			if strings.EqualFold(p.AuthorID, idOrAuthorID) {
				return &p, nil
			}
			for _, u := range p.ClaimedUUIDs {
				if strings.EqualFold(u, idOrAuthorID) {
					return &p, nil
				}
			}
		}
	}

	return nil, os.ErrNotExist
}

func (s *CensusServer) listCommunityProfiles() ([]CommunityProfile, error) {
	dir := s.getCommunityDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return []CommunityProfile{}, nil
		}
		return nil, err
	}

	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Name() < entries[j].Name()
	})

	profiles := make([]CommunityProfile, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") || strings.HasSuffix(entry.Name(), ".tmp") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			continue
		}
		var p CommunityProfile
		if err := json.Unmarshal(data, &p); err == nil {
			if p.AuthorID == "" {
				p.AuthorID = strings.TrimSuffix(entry.Name(), ".json")
			}
			if p.ClaimedUUIDs == nil {
				p.ClaimedUUIDs = []string{}
			}
			if p.GetID() != "" {
				profiles = append(profiles, p)
			}
		}
	}
	return profiles, nil
}

func (s *CensusServer) deleteCommunityProfile(authorID string) error {
	dir := s.getCommunityDir()
	target := filepath.Join(dir, fmt.Sprintf("%s.json", authorID))
	err := os.Remove(target)
	if err == nil {
		s.refreshCommunityCache()
		return nil
	}

	// Fallback: search directory for matching profile
	entries, readErr := os.ReadDir(dir)
	if readErr != nil {
		return err
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") || strings.HasSuffix(entry.Name(), ".tmp") {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		data, readDataErr := os.ReadFile(path)
		if readDataErr != nil {
			continue
		}
		var p CommunityProfile
		if errUnmarshal := json.Unmarshal(data, &p); errUnmarshal == nil {
			if strings.EqualFold(p.GetID(), authorID) {
				if rmErr := os.Remove(path); rmErr != nil {
					return rmErr
				}
				s.refreshCommunityCache()
				return nil
			}
		}
	}
	return err
}

const (
	scannerInitialBufSize = 64 * 1024
	scannerMaxLineSize    = 2 * 1024 * 1024 // 2 MB max per JSONL line
)

func (s *CensusServer) appendLine(line []byte) error {
	target := s.dataPath
	fi, err := os.Stat(target)
	if err == nil && fi.IsDir() {
		target = filepath.Join(target, "census.jsonl")
	}
	dir := filepath.Dir(target)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0750); err != nil {
			return err
		}
	}
	f, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0640)
	if err != nil {
		return err
	}

	n, err := f.Write(line)
	if err != nil {
		_ = f.Close()
		return err
	}
	if n != len(line) {
		_ = f.Close()
		return io.ErrShortWrite
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

func forEachLogLine(dataPath string, handleLine func(line []byte)) error {
	info, err := os.Stat(dataPath)
	if err != nil {
		return err
	}

	if info.IsDir() {
		entries, err := os.ReadDir(dataPath)
		if err != nil {
			return err
		}
		sort.Slice(entries, func(i, j int) bool {
			return entries[i].Name() < entries[j].Name()
		})
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			filePath := filepath.Join(dataPath, entry.Name())
			if err := scanSingleLogFile(filePath, handleLine); err != nil {
				return err
			}
		}
		return nil
	}

	return scanSingleLogFile(dataPath, handleLine)
}

func scanSingleLogFile(filePath string, handleLine func(line []byte)) error {
	f, err := os.Open(filePath)
	if err != nil {
		return err
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	buf := make([]byte, scannerInitialBufSize)
	scanner.Buffer(buf, scannerMaxLineSize)

	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		handleLine(line)
	}
	return scanner.Err()
}


func isCommunityProfileEnabled(p CommunityProfile) bool {
	return p.Enabled
}


func parseFlexibleTimestamp(s string) time.Time {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t
	}
	if t, err := time.Parse("2006-01-02 15:04:05", s); err == nil {
		return t
	}
	if t, err := time.Parse("2006-01-02", s); err == nil {
		return t
	}
	return time.Time{}
}

func getAuthorActivityTime(a *AuthorProfile) time.Time {
	tUp := parseFlexibleTimestamp(a.UpdatedAt)
	tRem := parseFlexibleTimestamp(a.LastRemasterAt)
	if tRem.After(tUp) {
		return tRem
	}
	return tUp
}

func sortAuthorsByActivity(authors []AuthorProfile) {
	sort.Slice(authors, func(i, j int) bool {
		ti := getAuthorActivityTime(&authors[i])
		tj := getAuthorActivityTime(&authors[j])
		if !ti.Equal(tj) {
			return ti.After(tj)
		}
		if authors[i].DisplayName != authors[j].DisplayName {
			return authors[i].DisplayName < authors[j].DisplayName
		}
		return authors[i].AuthorID < authors[j].AuthorID
	})
}

// Deprecated alias
func sortArtisansByActivity(artisans []AuthorProfile) {
	sortAuthorsByActivity(artisans)
}

type authorCollector struct {
	profile        CommunityProfile
	country        string
	lastRemasterAt string
	remasterCount  int
	installsCount  int
	latestRemaster *AuthorRemasterInfo
	liveDistrosMap map[string]*AuthorLiveSummary
}

func resolveAuthor(rec CensusRecord, directMachines map[string]map[string]bool, parentMap map[string]string, activeProfiles map[string]CommunityProfile) (directAuthor, derivedAuthor string) {
	uuid := strings.TrimSpace(rec.UUID)
	recAuthorID := strings.TrimSpace(rec.AuthorID)
	if recAuthorID == "" {
		recAuthorID = strings.TrimSpace(rec.ArtisanID) // fallback
	}

	// 1. Direct author by authenticated AuthorID
	if recAuthorID != "" {
		if _, ok := activeProfiles[recAuthorID]; ok {
			directAuthor = recAuthorID
		}
	}
	// 2. Direct author by machine UUID
	if directAuthor == "" && uuid != "" {
		for aID, machines := range directMachines {
			if machines[uuid] {
				directAuthor = aID
				break
			}
		}
	}

	// 3. Lineage via ParentID (direct or transitive)
	pID := strings.TrimSpace(rec.ParentID)
	if pID != "" {
		visited := make(map[string]bool)
		curr := pID
		for curr != "" && !visited[curr] {
			visited[curr] = true
			for aID, machines := range directMachines {
				if machines[curr] || curr == aID {
					derivedAuthor = aID
					break
				}
			}
			if derivedAuthor != "" {
				break
			}
			curr = parentMap[curr]
		}
	}

	return directAuthor, derivedAuthor
}

// Deprecated alias
func resolveArtisan(rec CensusRecord, directMachines map[string]map[string]bool, parentMap map[string]string, activeProfiles map[string]CommunityProfile) (directArtisan, derivedArtisan string) {
	return resolveAuthor(rec, directMachines, parentMap, activeProfiles)
}

var defaultGravatarClient = NewGravatarClient(6 * time.Hour)

type indexedCensusRecord struct {
	rec               CensusRecord
	uuid              string
	parentID          string
	authorID          string
	countryNorm       string
	distroNorm        string
	desktopNorm       string
	displayServerNorm string
	virtNorm          string
	archTrim          string
	initTrim          string
	versionTrim       string
	parsedTS          time.Time
	hasTS             bool
	dayUTC            string
	weekStart         string
	weekEnd           string
}

func parseTimestampUTC(ts string) (time.Time, bool) {
	ts = strings.TrimSpace(ts)
	if ts == "" {
		return time.Time{}, false
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02 15:04:05", "2006-01-02"} {
		if t, err := time.Parse(layout, ts); err == nil {
			return t.UTC(), true
		}
	}
	return time.Time{}, false
}

func weekBoundsUTC(t time.Time) (string, string) {
	offset := (int(t.Weekday()) + 6) % 7 // Monday = 0
	mon := time.Date(t.Year(), t.Month(), t.Day()-offset, 0, 0, 0, 0, time.UTC)
	sun := mon.AddDate(0, 0, 6)
	return mon.Format("2006-01-02"), sun.Format("2006-01-02")
}

func newIndexedCensusRecord(rec CensusRecord) indexedCensusRecord {
	authorID := strings.TrimSpace(rec.AuthorID)
	if authorID == "" {
		authorID = strings.TrimSpace(rec.ArtisanID)
	}
	ts, hasTS := parseTimestampUTC(rec.Timestamp)
	var dayStr, ws, we string
	if hasTS {
		dayStr = ts.Format("2006-01-02")
		ws, we = weekBoundsUTC(ts)
	}
	return indexedCensusRecord{
		rec:               rec,
		uuid:              strings.TrimSpace(rec.UUID),
		parentID:          strings.TrimSpace(rec.ParentID),
		authorID:          authorID,
		countryNorm:       recordCountry(rec),
		distroNorm:        recordDistro(rec),
		desktopNorm:       recordDesktop(rec),
		displayServerNorm: recordDisplayServer(rec),
		virtNorm:          recordVirt(rec),
		archTrim:          strings.TrimSpace(rec.System.Arch),
		initTrim:          strings.TrimSpace(rec.System.Init),
		versionTrim:       strings.TrimSpace(rec.EggsVersion),
		parsedTS:          ts,
		hasTS:             hasTS,
		dayUTC:            dayStr,
		weekStart:         ws,
		weekEnd:           we,
	}
}

func loadIndexedRecordsFromDisk(dataPath string) ([]indexedCensusRecord, time.Time, error) {
	now := time.Now().UTC()
	if dataPath == "" {
		return nil, now, nil
	}
	info, err := os.Stat(dataPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, now, nil
		}
		return nil, now, err
	}
	lastMod := info.ModTime().UTC()
	if info.IsDir() {
		if entries, readErr := os.ReadDir(dataPath); readErr == nil {
			for _, e := range entries {
				if e.IsDir() {
					continue
				}
				if fi, statErr := e.Info(); statErr == nil && fi.ModTime().After(lastMod) {
					lastMod = fi.ModTime().UTC()
				}
			}
		}
	}

	// Pre-size capacity roughly (~300 bytes/record) to reduce slice reallocations at startup.
	estCap := 64
	if !info.IsDir() && info.Size() > 0 {
		if approx := int(info.Size()/280) + 16; approx > estCap {
			estCap = approx
		}
	}
	records := make([]indexedCensusRecord, 0, estCap)
	err = forEachLogLine(dataPath, func(line []byte) {
		var rec CensusRecord
		if unmarshalErr := json.Unmarshal(line, &rec); unmarshalErr != nil {
			return
		}
		records = append(records, newIndexedCensusRecord(rec))
	})
	if err != nil {
		if os.IsNotExist(err) {
			return nil, now, nil
		}
		return nil, lastMod, err
	}
	return records, lastMod, nil
}

func loadActiveCommunityProfilesFromDisk(commDir string) ([]CommunityProfile, error) {
	if commDir == "" {
		return []CommunityProfile{}, nil
	}
	entries, err := os.ReadDir(commDir)
	if err != nil {
		if os.IsNotExist(err) {
			return []CommunityProfile{}, nil
		}
		return nil, err
	}
	profiles := make([]CommunityProfile, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") || strings.HasSuffix(entry.Name(), ".tmp") {
			continue
		}
		data, readErr := os.ReadFile(filepath.Join(commDir, entry.Name()))
		if readErr != nil {
			continue
		}
		var p CommunityProfile
		if unmarshalErr := json.Unmarshal(data, &p); unmarshalErr != nil {
			continue
		}
		if p.AuthorID == "" {
			p.AuthorID = strings.TrimSuffix(entry.Name(), ".json")
		}
		if p.ClaimedUUIDs == nil {
			p.ClaimedUUIDs = []string{}
		}
		if p.GetID() == "" || !isCommunityProfileEnabled(p) {
			continue
		}
		profiles = append(profiles, p)
	}
	return profiles, nil
}

func enrichAuthorsFromIndexedRecords(records []indexedCensusRecord, profiles []CommunityProfile, gClients ...*GravatarClient) []AuthorProfile {
	if len(profiles) == 0 {
		return []AuthorProfile{}
	}

	gClient := defaultGravatarClient
	if len(gClients) > 0 && gClients[0] != nil {
		gClient = gClients[0]
	}

	collectors := make(map[string]*authorCollector, len(profiles))
	activeMap := make(map[string]CommunityProfile, len(profiles))
	directMachines := make(map[string]map[string]bool, len(profiles))
	parentMap := make(map[string]string)

	for _, p := range profiles {
		id := p.GetID()
		activeMap[id] = p
		collectors[id] = &authorCollector{
			profile:        p,
			liveDistrosMap: make(map[string]*AuthorLiveSummary),
		}
		directMachines[id] = make(map[string]bool, len(p.ClaimedUUIDs))
		for _, u := range p.ClaimedUUIDs {
			directMachines[id][u] = true
		}
	}

	if len(records) > 0 {
		// Pass 1: Build direct machines & parent lineage in memory
		for i := range records {
			ir := &records[i]
			if ir.uuid == "" {
				continue
			}
			if ir.authorID != "" {
				if _, ok := activeMap[ir.authorID]; ok {
					directMachines[ir.authorID][ir.uuid] = true
				}
			}
			if ir.parentID != "" {
				parentMap[ir.uuid] = ir.parentID
			}
		}

		// Pass 2: Aggregate stats & lineage in memory
		for i := range records {
			ir := &records[i]
			rec := ir.rec

			directAuthor, derivedAuthor := resolveAuthor(rec, directMachines, parentMap, activeMap)

			if directAuthor != "" {
				col := collectors[directAuthor]
				if rec.Country != "" {
					col.country = strings.TrimSpace(rec.Country)
				}
				if rec.Action == "remaster" {
					col.remasterCount++

					tRec := ir.parsedTS
					tOld := parseFlexibleTimestamp(col.lastRemasterAt)
					isNewer := false
					if col.lastRemasterAt == "" {
						isNewer = true
					} else if !tRec.IsZero() && !tOld.IsZero() {
						isNewer = tRec.After(tOld) || tRec.Equal(tOld)
					} else {
						isNewer = rec.Timestamp >= col.lastRemasterAt
					}

					if isNewer {
						col.lastRemasterAt = rec.Timestamp
						if rec.Country != "" {
							col.country = strings.TrimSpace(rec.Country)
						}
						col.latestRemaster = &AuthorRemasterInfo{
							Distro:         rec.Distro,
							System:         rec.System,
							Country:        col.country,
							Timestamp:      rec.Timestamp,
							LastRemasterAt: rec.Timestamp,
							Count:          col.remasterCount,
						}
					}

					distroName := strings.TrimSpace(rec.Distro.ID)
					if distroName == "" {
						distroName = "linux"
					}
					version := strings.TrimSpace(rec.Distro.Release)
					if version == "" {
						version = strings.TrimSpace(rec.Distro.Codename)
					}
					desktop := ir.desktopNorm
					arch := ir.archTrim
					key := fmt.Sprintf("%s|%s|%s|%s", distroName, version, desktop, arch)
					if existing, exists := col.liveDistrosMap[key]; exists {
						existing.Count++
						tOldSeen := parseFlexibleTimestamp(existing.LastSeen)
						if existing.LastSeen == "" || (!tRec.IsZero() && tRec.After(tOldSeen)) || rec.Timestamp >= existing.LastSeen {
							existing.LastSeen = rec.Timestamp
						}
					} else {
						col.liveDistrosMap[key] = &AuthorLiveSummary{
							DistroName: distroName,
							Version:    version,
							Desktop:    desktop,
							Arch:       arch,
							Count:      1,
							LastSeen:   rec.Timestamp,
						}
					}
				}
			}

			if rec.Action == "sysinstall" && derivedAuthor != "" {
				col := collectors[derivedAuthor]
				col.installsCount++
			}
		}
	}

	authors := make([]AuthorProfile, 0, len(collectors))
	for id, col := range collectors {
		p := col.profile
		if col.latestRemaster != nil {
			col.latestRemaster.Count = col.remasterCount
		}

		liveDistros := make([]AuthorLiveSummary, 0, len(col.liveDistrosMap))
		for _, ld := range col.liveDistrosMap {
			liveDistros = append(liveDistros, *ld)
		}
		sort.Slice(liveDistros, func(i, j int) bool {
			if liveDistros[i].Count != liveDistros[j].Count {
				return liveDistros[i].Count > liveDistros[j].Count
			}
			if liveDistros[i].LastSeen != liveDistros[j].LastSeen {
				return liveDistros[i].LastSeen > liveDistros[j].LastSeen
			}
			return liveDistros[i].DistroName < liveDistros[j].DistroName
		})

		machinesCount := len(p.ClaimedUUIDs)
		if len(directMachines[id]) > machinesCount {
			machinesCount = len(directMachines[id])
		}

		dispName, avatarURL, profileURL := gClient.Resolve(id)

		author := AuthorProfile{
			AuthorID:       id,
			DisplayName:    dispName,
			AvatarURL:      avatarURL,
			ProfileURL:     profileURL,
			ClaimedUUIDs:   p.ClaimedUUIDs,
			Enabled:        p.Enabled,
			CreatedAt:      p.CreatedAt,
			UpdatedAt:      p.UpdatedAt,
			Country:        col.country,
			LastRemasterAt: col.lastRemasterAt,
			MachinesCount:  machinesCount,
			RemasterCount:  col.remasterCount,
			InstallsCount:  col.installsCount,
			LiveDistros:    liveDistros,
			LatestRemaster: col.latestRemaster,
		}
		authors = append(authors, author)
	}

	sortAuthorsByActivity(authors)
	return authors
}

func enrichAuthors(dataPath string, profiles []CommunityProfile, gClients ...*GravatarClient) []AuthorProfile {
	if len(profiles) == 0 {
		return []AuthorProfile{}
	}
	var records []indexedCensusRecord
	if dataPath != "" {
		records, _, _ = loadIndexedRecordsFromDisk(dataPath)
	}
	return enrichAuthorsFromIndexedRecords(records, profiles, gClients...)
}

// Deprecated alias
func enrichArtisans(dataPath string, profiles []CommunityProfile, gClients ...*GravatarClient) []AuthorProfile {
	return enrichAuthors(dataPath, profiles, gClients...)
}

func (s *CensusServer) enrichSingleProfile(profile CommunityProfile, _ string) AuthorProfile {
	records := s.snapshotRecords()
	s.mu.RLock()
	gClient := s.gravatarClient
	s.mu.RUnlock()

	res := enrichAuthorsFromIndexedRecords(records, []CommunityProfile{profile}, gClient)
	if len(res) > 0 {
		return res[0]
	}
	if gClient == nil {
		gClient = defaultGravatarClient
	}
	dispName, avatarURL, profileURL := gClient.Resolve(profile.GetID())
	return AuthorProfile{
		AuthorID:      profile.GetID(),
		DisplayName:   dispName,
		AvatarURL:     avatarURL,
		ProfileURL:    profileURL,
		ClaimedUUIDs:  profile.ClaimedUUIDs,
		Enabled:       profile.Enabled,
		CreatedAt:     profile.CreatedAt,
		UpdatedAt:     profile.UpdatedAt,
		MachinesCount: len(profile.ClaimedUUIDs),
	}
}

func loadEnrichedAuthors(dataPath, commDir string, gClients ...*GravatarClient) ([]AuthorProfile, error) {
	profiles, err := loadActiveCommunityProfilesFromDisk(commDir)
	if err != nil {
		return nil, err
	}
	if len(profiles) == 0 {
		return []AuthorProfile{}, nil
	}
	return enrichAuthors(dataPath, profiles, gClients...), nil
}

// Deprecated alias
func loadEnrichedArtisans(dataPath, commDir string, gClients ...*GravatarClient) ([]AuthorProfile, error) {
	return loadEnrichedAuthors(dataPath, commDir, gClients...)
}

func recordCountry(r CensusRecord) string {
	c := strings.TrimSpace(r.Country)
	if c == "" {
		return "XX"
	}
	return c
}

func recordDistro(r CensusRecord) string {
	d := strings.TrimSpace(r.Distro.ID)
	if d == "" {
		return "unknown"
	}
	return d
}

func recordDesktop(r CensusRecord) string {
	d := strings.TrimSpace(r.System.Desktop)
	if d == "" {
		return "headless/cli"
	}
	return d
}

func recordDisplayServer(r CensusRecord) string {
	d := strings.TrimSpace(r.System.DisplayServer)
	if d == "" {
		return "headless/cli"
	}
	return d
}

func recordVirt(r CensusRecord) string {
	v := strings.TrimSpace(r.System.Virt)
	if v == "" || v == "none" || v == "physical/none" {
		return "bare-metal"
	}
	return v
}

func (f CensusFilter) Matches(rec CensusRecord) bool {
	if f.Country != "" && !strings.EqualFold(recordCountry(rec), f.Country) {
		return false
	}
	if f.Distro != "" && !strings.EqualFold(recordDistro(rec), f.Distro) {
		return false
	}
	if f.Desktop != "" && !strings.EqualFold(recordDesktop(rec), f.Desktop) {
		return false
	}
	if f.DisplayServer != "" && !strings.EqualFold(recordDisplayServer(rec), f.DisplayServer) {
		return false
	}
	if f.Version != "" && !strings.EqualFold(strings.TrimSpace(rec.EggsVersion), f.Version) {
		return false
	}
	if f.Init != "" && !strings.EqualFold(strings.TrimSpace(rec.System.Init), f.Init) {
		return false
	}
	if f.Virt != "" && !strings.EqualFold(recordVirt(rec), f.Virt) {
		return false
	}
	if f.Arch != "" && !strings.EqualFold(strings.TrimSpace(rec.System.Arch), f.Arch) {
		return false
	}
	return true
}

func (f CensusFilter) MatchesIndexed(ir *indexedCensusRecord) bool {
	if f.Country != "" && !strings.EqualFold(ir.countryNorm, f.Country) {
		return false
	}
	if f.Distro != "" && !strings.EqualFold(ir.distroNorm, f.Distro) {
		return false
	}
	if f.Desktop != "" && !strings.EqualFold(ir.desktopNorm, f.Desktop) {
		return false
	}
	if f.DisplayServer != "" && !strings.EqualFold(ir.displayServerNorm, f.DisplayServer) {
		return false
	}
	if f.Version != "" && !strings.EqualFold(ir.versionTrim, f.Version) {
		return false
	}
	if f.Init != "" && !strings.EqualFold(ir.initTrim, f.Init) {
		return false
	}
	if f.Virt != "" && !strings.EqualFold(ir.virtNorm, f.Virt) {
		return false
	}
	if f.Arch != "" && !strings.EqualFold(ir.archTrim, f.Arch) {
		return false
	}
	return true
}

func summarizeIndexedRecords(records []indexedCensusRecord, activeProfiles []CommunityProfile, gClient *GravatarClient, filter CensusFilter) CensusSummary {
	return summarizeIndexedRecordsAt(records, activeProfiles, gClient, filter, time.Now().UTC())
}

func summarizeIndexedRecordsAt(records []indexedCensusRecord, activeProfiles []CommunityProfile, gClient *GravatarClient, filter CensusFilter, now time.Time) CensusSummary {
	if gClient == nil {
		gClient = defaultGravatarClient
	}

	activeArtisansMap := make(map[string]CommunityProfile, len(activeProfiles))
	directMachines := make(map[string]map[string]bool, len(activeProfiles))
	for _, p := range activeProfiles {
		aID := p.GetID()
		if aID == "" || !isCommunityProfileEnabled(p) {
			continue
		}
		activeArtisansMap[aID] = p
		directMachines[aID] = make(map[string]bool, len(p.ClaimedUUIDs))
		for _, u := range p.ClaimedUUIDs {
			directMachines[aID][u] = true
		}
	}
	var parentMap map[string]string
	if len(activeArtisansMap) > 0 {
		parentMap = make(map[string]string)
	}

	summary := CensusSummary{
		RecentEvents:      make([]RecentEvent, 0, 10),
		RecentSysinstalls: make([]RecentEvent, 0, 10),
		RecentRemasters:   make([]RecentEvent, 0, 10),
		TopInstallations:  make([]TopInstallation, 0, 10),
		ByAction:          make(map[string]int),
		ByDistro:          make(map[string]int),
		ByArch:            make(map[string]int),
		ByDesktop:         make(map[string]int),
		ByDisplayServer:   make(map[string]int),
		ByVirt:            make(map[string]int),
		ByInit:            make(map[string]int),
		ByCountry:         make(map[string]int),
		ByVersion:         make(map[string]int),
	}
	uniqueUUIDs := make(map[string]struct{})
	uniqueSysinstalls := make(map[string]*indexedCensusRecord)
	weeklyMap := make(map[string]*WeeklyTrendItem)
	firstSeen := make(map[string]time.Time)
	remasterByUUID := make(map[string]*indexedCensusRecord)
	downstreamInstalls := make(map[string]int)
	sysinstallByParent := make(map[string]*indexedCensusRecord)

	const dailyGrowthPreviousDays = 7
	const dailyGrowthDays = dailyGrowthPreviousDays + 1

	refNow := now.UTC()
	todayStart := time.Date(refNow.Year(), refNow.Month(), refNow.Day(), 0, 0, 0, 0, time.UTC)
	dailyWindowStart := todayStart.AddDate(0, 0, -dailyGrowthPreviousDays)
	tomorrowStart := todayStart.AddDate(0, 0, 1)
	dailyList := make([]DailyTrendItem, dailyGrowthDays)
	dailyIndexByDate := make(map[string]int, dailyGrowthDays)
	for i := 0; i < dailyGrowthDays; i++ {
		offset := i - dailyGrowthPreviousDays
		dayTime := todayStart.AddDate(0, 0, offset)
		dateStr := dayTime.Format("2006-01-02")
		dailyList[i] = DailyTrendItem{
			Label: dayTime.Weekday().String(),
			Date:  dateStr,
		}
		dailyIndexByDate[dateStr] = i
	}

	ensureWeekByBounds := func(ws, we string) *WeeklyTrendItem {
		w, ok := weeklyMap[ws]
		if !ok {
			w = &WeeklyTrendItem{WeekStart: ws, WeekEnd: we}
			weeklyMap[ws] = w
		}
		return w
	}

	allByVersion := make(map[string]int)
	if !filter.IsEmpty() {
		fCopy := filter
		summary.Filters = &fCopy
	}

	hasActiveAuthors := len(activeArtisansMap) > 0
	noFilter := filter.IsEmpty()

	// Pass 1: Build direct machines, parent lineage & global remaster/version lookup
	for i := range records {
		ir := &records[i]
		if ir.rec.EggsVersion != "" {
			allByVersion[ir.rec.EggsVersion]++
		}
		if ir.uuid == "" {
			continue
		}
		if ir.rec.Action == "remaster" {
			remasterByUUID[ir.uuid] = ir
		}
		if hasActiveAuthors {
			if ir.authorID != "" {
				if _, ok := activeArtisansMap[ir.authorID]; ok {
					directMachines[ir.authorID][ir.uuid] = true
				}
			}
			if ir.parentID != "" {
				parentMap[ir.uuid] = ir.parentID
			}
		}
	}

	// Pass 2: Aggregate matching events in memory
	for i := range records {
		ir := &records[i]
		if !noFilter && !filter.MatchesIndexed(ir) {
			continue
		}
		rec := ir.rec
		summary.TotalEvents++
		if ir.uuid != "" {
			uniqueUUIDs[ir.uuid] = struct{}{}
			if rec.Action == "sysinstall" {
				uniqueSysinstalls[ir.uuid] = ir
			} else if rec.Action == "remaster" {
				remasterByUUID[ir.uuid] = ir
			}
		}
		if rec.Action == "sysinstall" && ir.parentID != "" && ir.parentID != ir.uuid {
			downstreamInstalls[ir.parentID]++
			if _, ok := sysinstallByParent[ir.parentID]; !ok {
				sysinstallByParent[ir.parentID] = ir
			}
		}
		if ir.hasTS {
			w := ensureWeekByBounds(ir.weekStart, ir.weekEnd)
			w.Events++
			if rec.Action == "remaster" {
				w.Remasters++
			} else if rec.Action == "sysinstall" {
				w.Sysinstalls++
			}
			if idx, ok := dailyIndexByDate[ir.dayUTC]; ok {
				d := &dailyList[idx]
				d.Events++
				if rec.Action == "remaster" {
					d.Remasters++
				} else if rec.Action == "sysinstall" {
					d.Sysinstalls++
				}
			}
			if ir.uuid != "" {
				if prev, exists := firstSeen[ir.uuid]; !exists || ir.parsedTS.Before(prev) {
					firstSeen[ir.uuid] = ir.parsedTS
				}
			}
		}
		if rec.Action != "" {
			summary.ByAction[rec.Action]++
		}
		if rec.Distro.ID != "" {
			summary.ByDistro[rec.Distro.ID]++
		}
		if rec.System.Arch != "" {
			summary.ByArch[rec.System.Arch]++
		}
		summary.ByDesktop[ir.desktopNorm]++
		summary.ByDisplayServer[ir.displayServerNorm]++
		summary.ByVirt[ir.virtNorm]++

		if rec.System.Init != "" {
			summary.ByInit[rec.System.Init]++
		}
		if rec.Options.Clone {
			if rec.Action == "remaster" {
				summary.RemasterClones++
			} else if rec.Action == "sysinstall" {
				summary.SysinstallClones++
			}
		}
		if rec.Options.Coexist {
			summary.CoexistCount++
		}
		if rec.Country != "" {
			summary.ByCountry[rec.Country]++
		}
		if rec.EggsVersion != "" {
			summary.ByVersion[rec.EggsVersion]++
		}
	}

	toRecentEvent := func(ir *indexedCensusRecord) RecentEvent {
		r := ir.rec
		ev := RecentEvent{
			Date:          formatEventDate(r.Timestamp),
			Country:       ir.countryNorm,
			Distro:        ir.distroNorm,
			Desktop:       ir.desktopNorm,
			DisplayServer: ir.displayServerNorm,
			Arch:          ir.archTrim,
			EggsVersion:   ir.versionTrim,
			Clone:         r.Options.Clone,
			Remaster:      r.Action == "remaster",
			Sysinstall:    r.Action == "sysinstall",
		}

		if hasActiveAuthors {
			directAuthor, derivedAuthor := resolveAuthor(r, directMachines, parentMap, activeArtisansMap)
			authorID := directAuthor
			if authorID == "" {
				authorID = derivedAuthor
			}
			if authorID != "" {
				dispName, _, profURL := gClient.Resolve(authorID)
				ev.AuthorNickname = dispName
				ev.AuthorURL = profURL
				ev.ArtisanNickname = dispName
				ev.ArtisanURL = profURL
			}
		}
		return ev
	}

	// Collect up to 10 most recent events, sysinstalls, and remasters by scanning backwards
	for i := len(records) - 1; i >= 0; i-- {
		ir := &records[i]
		if !noFilter && !filter.MatchesIndexed(ir) {
			continue
		}
		needAll := len(summary.RecentEvents) < 10
		needSys := ir.rec.Action == "sysinstall" && len(summary.RecentSysinstalls) < 10
		needRem := ir.rec.Action == "remaster" && len(summary.RecentRemasters) < 10
		if needAll || needSys || needRem {
			ev := toRecentEvent(ir)
			if needAll {
				summary.RecentEvents = append(summary.RecentEvents, ev)
			}
			if needSys {
				summary.RecentSysinstalls = append(summary.RecentSysinstalls, ev)
			}
			if needRem {
				summary.RecentRemasters = append(summary.RecentRemasters, ev)
			}
		}
		if len(summary.RecentEvents) >= 10 && len(summary.RecentSysinstalls) >= 10 && len(summary.RecentRemasters) >= 10 {
			break
		}
	}

	summary.UniqueMachines = len(uniqueUUIDs)
	summary.TotalCountries = len(summary.ByCountry)
	summary.TotalDistros = len(summary.ByDistro)
	summary.CountryCount = summary.TotalCountries
	summary.DistroCount = summary.TotalDistros
	summary.LatestVersion = latestReleaseFromVersions(allByVersion)

	// Aggregate unique sysinstall installations
	type groupKey struct {
		country        string
		distro         string
		desktop        string
		displayServer  string
		arch           string
		eggsVersion    string
		authorNickname string
		authorURL      string
	}
	groupCounts := make(map[groupKey]int, len(uniqueSysinstalls))
	for _, ir := range uniqueSysinstalls {
		arch := ir.archTrim
		if arch == "" {
			arch = "unknown"
		}
		ver := ir.versionTrim
		if ver == "" {
			ver = "unknown"
		}

		authorNick := ""
		authorURL := ""
		if hasActiveAuthors {
			directAuthor, derivedAuthor := resolveAuthor(ir.rec, directMachines, parentMap, activeArtisansMap)
			authorID := directAuthor
			if authorID == "" {
				authorID = derivedAuthor
			}
			if authorID != "" {
				authorNick, _, authorURL = gClient.Resolve(authorID)
			}
		}

		key := groupKey{
			country:        ir.countryNorm,
			distro:         ir.distroNorm,
			desktop:        ir.desktopNorm,
			displayServer:  ir.displayServerNorm,
			arch:           arch,
			eggsVersion:    ver,
			authorNickname: authorNick,
			authorURL:      authorURL,
		}
		groupCounts[key]++
	}

	topList := make([]TopInstallation, 0, len(groupCounts))
	for k, count := range groupCounts {
		topList = append(topList, TopInstallation{
			Country:         k.country,
			Distro:          k.distro,
			Desktop:         k.desktop,
			DisplayServer:   k.displayServer,
			Arch:            k.arch,
			EggsVersion:     k.eggsVersion,
			SumSysinstall:   count,
			AuthorNickname:  k.authorNickname,
			AuthorURL:       k.authorURL,
			ArtisanNickname: k.authorNickname,
			ArtisanURL:      k.authorURL,
		})
	}

	sort.Slice(topList, func(i, j int) bool {
		if topList[i].SumSysinstall != topList[j].SumSysinstall {
			return topList[i].SumSysinstall > topList[j].SumSysinstall
		}
		if topList[i].Distro != topList[j].Distro {
			return topList[i].Distro < topList[j].Distro
		}
		if topList[i].Country != topList[j].Country {
			return topList[i].Country < topList[j].Country
		}
		if topList[i].Desktop != topList[j].Desktop {
			return topList[i].Desktop < topList[j].Desktop
		}
		if topList[i].DisplayServer != topList[j].DisplayServer {
			return topList[i].DisplayServer < topList[j].DisplayServer
		}
		if topList[i].Arch != topList[j].Arch {
			return topList[i].Arch < topList[j].Arch
		}
		if topList[i].EggsVersion != topList[j].EggsVersion {
			return topList[i].EggsVersion < topList[j].EggsVersion
		}
		return topList[i].AuthorNickname < topList[j].AuthorNickname
	})

	if len(topList) > 10 {
		topList = topList[:10]
	}
	summary.TopInstallations = topList

	// Weekly and daily growth (chronological)
	for _, ts := range firstSeen {
		ws, we := weekBoundsUTC(ts)
		w := ensureWeekByBounds(ws, we)
		w.NewMachines++

		if !ts.Before(dailyWindowStart) && ts.Before(tomorrowStart) {
			if idx, ok := dailyIndexByDate[ts.Format("2006-01-02")]; ok {
				dailyList[idx].NewMachines++
			}
		}
	}
	if len(weeklyMap) > 0 {
		weeklyList := make([]WeeklyTrendItem, 0, len(weeklyMap))
		for _, w := range weeklyMap {
			weeklyList = append(weeklyList, *w)
		}
		sort.Slice(weeklyList, func(i, j int) bool {
			return weeklyList[i].WeekStart < weeklyList[j].WeekStart
		})
		summary.WeeklyGrowth = weeklyList
		summary.DailyGrowth = dailyList
	}

	// Top remasters by downstream sysinstalls (parent_id)
	if len(downstreamInstalls) > 0 {
		remList := make([]TopRemasterItem, 0, len(downstreamInstalls))
		for pid, count := range downstreamInstalls {
			ref, ok := remasterByUUID[pid]
			if !ok {
				ref = sysinstallByParent[pid]
			}
			var country, distro, desktop, arch string
			var refRec CensusRecord
			if ref != nil {
				country = ref.countryNorm
				distro = ref.distroNorm
				desktop = ref.desktopNorm
				arch = ref.archTrim
				if arch == "" {
					if sysRef := sysinstallByParent[pid]; sysRef != nil {
						arch = sysRef.archTrim
					}
				}
				refRec = ref.rec
			} else {
				country = "XX"
				distro = "unknown"
				desktop = "headless/cli"
			}
			authorNick := ""
			authorURL := ""
			if hasActiveAuthors && ref != nil {
				directAuthor, derivedAuthor := resolveAuthor(refRec, directMachines, parentMap, activeArtisansMap)
				authorID := directAuthor
				if authorID == "" {
					authorID = derivedAuthor
				}
				if authorID != "" {
					authorNick, _, authorURL = gClient.Resolve(authorID)
				}
			}
			remList = append(remList, TopRemasterItem{
				ParentID:       pid,
				Country:        country,
				Distro:         distro,
				Desktop:        desktop,
				Arch:           arch,
				AuthorNickname: authorNick,
				AuthorURL:      authorURL,
				Installs:       count,
			})
		}
		sort.Slice(remList, func(i, j int) bool {
			if remList[i].Installs != remList[j].Installs {
				return remList[i].Installs > remList[j].Installs
			}
			return remList[i].ParentID < remList[j].ParentID
		})
		if len(remList) > 10 {
			remList = remList[:10]
		}
		summary.TopRemasters = remList
	}

	if len(activeProfiles) > 0 {
		authors := enrichAuthorsFromIndexedRecords(records, activeProfiles, gClient)
		summary.Authors = authors
		summary.Artisans = authors
	}

	return summary
}

func loadCensusSummary(dataPath string, opts ...interface{}) (CensusSummary, error) {
	var commDir string
	var gClient *GravatarClient
	var filter CensusFilter
	for _, opt := range opts {
		switch v := opt.(type) {
		case string:
			if commDir == "" {
				commDir = v
			}
		case *GravatarClient:
			gClient = v
		case CensusFilter:
			filter = v
		case *CensusFilter:
			if v != nil {
				filter = *v
			}
		}
	}
	if commDir == "" {
		if dataPath != "" {
			fi, err := os.Stat(dataPath)
			if err == nil && fi.IsDir() {
				commDir = filepath.Join(dataPath, "community")
			} else {
				commDir = filepath.Join(filepath.Dir(dataPath), "community")
			}
		} else {
			commDir = "/var/lib/penguins-census/community"
		}
	}
	if gClient == nil {
		gClient = defaultGravatarClient
	}

	records, _, err := loadIndexedRecordsFromDisk(dataPath)
	if err != nil {
		return CensusSummary{}, err
	}
	activeProfiles, _ := loadActiveCommunityProfilesFromDisk(commDir)
	return summarizeIndexedRecords(records, activeProfiles, gClient, filter), nil
}

