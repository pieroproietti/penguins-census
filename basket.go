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
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	defaultBasketDir         = "/var/www/html/basket"
	minBasketDownloadSize    = 4096 // 4 KiB minimum payload to ignore 0-byte or 1-byte Range probes
	defaultBasketScanTTL     = 15 * time.Second
	currentBasketStateSchema = 2
	packageFamilyEggs        = "eggs"
)

var knownPackagePlatformTokens = map[string]bool{
	"linux":       true,
	"darwin":      true,
	"windows":     true,
	"freebsd":     true,
	"amd64":       true,
	"x86_64":      true,
	"x64":         true,
	"arm64":       true,
	"aarch64":     true,
	"riscv64":     true,
	"loong64":     true,
	"loongarch64": true,
	"i386":        true,
	"i686":        true,
	"386":         true,
	"armhf":       true,
	"armv7":       true,
	"ppc64le":     true,
	"s390x":       true,
	"any":         true,
	"all":         true,
}

type basketAssetKind int

const (
	basketKindUnknown basketAssetKind = iota
	basketKindPackage
	basketKindNakedISO
)

var (
	// Matches privacy-first Apache CustomLog lines without IP addresses:
	// 2026-12-31T12:30:05Z GET 200 18452310 "-" "/basket/packages/..." ["User-Agent"]
	basketCustomLogPattern = regexp.MustCompile(`^(\S+)\s+([A-Z]+)\s+(\d{3})\s+(\d+|-)\s+"([^"]*)"\s+"([^"]+)"(?:\s+"([^"]*)")?\s*$`)

	// Matches standard Apache common / combined / vhost_combined access log lines (IP prefix ignored):
	// ... [31/Dec/2026:11:20:05 +0100] "GET /basket/... HTTP/1.1" 200 18452310 ["referer" "User-Agent"]
	apacheAccessLogPattern = regexp.MustCompile(`\[([^\]]+)\]\s+"([A-Z]+)\s+(\S+)\s+HTTP/[^"]+"\s+(\d{3})\s+(\d+|-)(?:\s+"[^"]*"\s+"([^"]*)")?`)

	// Extracts upstream version (X.Y.Z) and optional 1-2 digit package revision from package filenames.
	packageStemVersionPattern = regexp.MustCompile(`(?:^|[_-])(?:\d+:)?[vV]?(\d+\.\d+\.\d+)(?:_p(\d{1,2}))?(?:-(r?)(\d+))?(?:[~+][A-Za-z0-9.+~]+)?(?:$|[_.-])`)
	cleanTagParsePattern      = regexp.MustCompile(`^[vV]?(\d+\.\d+\.\d+)(?:-(\d{1,2}))?$`)
	devSuffixPattern          = regexp.MustCompile(`(?i)(?:^|[_.-])(dev|devel|alpha|beta|rc)\d*(?:$|[_.-])`)

	botUserAgentTokens = []string{
		"bot", "crawl", "spider", "slurp", "ahrefs", "semrush",
		"mj12", "dotbot", "baiduspider", "yandex", "bingpreview",
		"facebookexternalhit", "bytespider", "gptbot", "claudebot",
		"petalbot", "censys", "shodan", "archive.org",
	}
)

type parsedPackageVersion struct {
	Base      string
	Rev       string
	IsAlpineR bool
}

func (v parsedPackageVersion) IsValid() bool {
	return v.Base != ""
}

// EffectiveRev unifies initial release revisions across packaging formats:
// git tag v26.12.23 (""), Debian/RPM/Arch -1 ("1"), and Alpine -r0 ("0") all represent revision 1,
// while point revisions (-2, -3, -4, -r4, _p4) map to 2, 3, 4, etc.
func (v parsedPackageVersion) EffectiveRev() int {
	if v.Rev == "" {
		return 1
	}
	n, err := strconv.Atoi(v.Rev)
	if err != nil || n <= 1 {
		return 1
	}
	return n
}

func (v parsedPackageVersion) TagString() string {
	if v.Base == "" {
		return ""
	}
	if eff := v.EffectiveRev(); eff > 1 {
		return fmt.Sprintf("v%s-%d", v.Base, eff)
	}
	return "v" + v.Base
}

func (v parsedPackageVersion) MatchesTarget(target parsedPackageVersion) bool {
	if !v.IsValid() || !target.IsValid() {
		return false
	}
	return v.Base == target.Base && v.EffectiveRev() == target.EffectiveRev()
}

func isNewerPackageTarget(cand, cur parsedPackageVersion) bool {
	if !cand.IsValid() {
		return false
	}
	if !cur.IsValid() {
		return true
	}
	cmp := compareVersions(cand.Base, cur.Base)
	if cmp != 0 {
		return cmp > 0
	}
	return cand.EffectiveRev() > cur.EffectiveRev()
}

func parseReleaseTagVersion(tag string) parsedPackageVersion {
	tag = strings.TrimSpace(tag)
	m := cleanTagParsePattern.FindStringSubmatch(tag)
	if m == nil {
		return parsedPackageVersion{}
	}
	return parsedPackageVersion{
		Base: m[1],
		Rev:  m[2],
	}
}

func hasASCIILetter(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') {
			return true
		}
	}
	return false
}

func isNonInstallerMetadataFilename(lowerBase string) bool {
	switch lowerBase {
	case "packages", "release", "inrelease", "sources", "contents", "index",
		"readme", "license", "copying", "changelog", "authors", "notice",
		"makefile", "dockerfile":
		return true
	}
	for _, tok := range []string{
		"sha256", "sha512", "sha384", "sha1", "md5", "b2sum", "checksum",
		"readme", "license", "copying", "changelog",
	} {
		if strings.Contains(lowerBase, tok) {
			return true
		}
	}
	return false
}

// extractPackageStem recognizes both traditional package archives (.deb, .rpm, .apk, .pkg.tar.zst, etc.)
// and standalone pure-Go installer executables in /basket/packages/ (such as eggs-setup-<version>-<arch>,
// which Have no file extension and install eggs, chef, and wizard), while excluding checksums, signatures,
// scripts, and web/index metadata files.
func extractPackageStem(filename string) (stem string, hasKnownExt bool, ok bool) {
	baseName := path.Base(strings.ReplaceAll(strings.TrimSpace(filename), "\\", "/"))
	if baseName == "" || baseName == "." || baseName == "/" ||
		strings.HasPrefix(baseName, ".") || strings.HasSuffix(baseName, "~") {
		return "", false, false
	}

	lower := strings.ToLower(baseName)
	if isNonInstallerMetadataFilename(lower) {
		return "", false, false
	}

	for _, ext := range []string{
		".pkg.tar.zst",
		".pkg.tar.xz",
		".pkg.tar.gz",
		".appimage",
		".deb",
		".rpm",
		".apk",
		".bin",
		".run",
	} {
		if strings.HasSuffix(lower, ext) && len(baseName) > len(ext) {
			return baseName[:len(baseName)-len(ext)], true, true
		}
	}

	if !hasASCIILetter(baseName) {
		return "", false, false
	}

	// Extensionless executable without version in basename (e.g. eggs-setup-amd64 symlink or inside vX.Y.Z/ subdir)
	if !strings.Contains(baseName, ".") {
		return baseName, false, true
	}

	// Extensionless executable with X.Y.Z version in basename (e.g. eggs-setup-26.12.23-amd64):
	// every '.' in baseName must belong strictly to the X.Y.Z version token, rejecting any trailing .ext
	// such as .sha256, .sig, .asc, .txt, .html, .sh, .tar.gz, .tmp, etc.
	idx := packageStemVersionPattern.FindStringSubmatchIndex(baseName)
	if idx == nil || idx[2] < 0 || idx[3] < 0 {
		return "", false, false
	}
	if strings.Contains(baseName[:idx[2]], ".") || strings.Contains(baseName[idx[3]:], ".") {
		return "", false, false
	}
	return baseName, false, true
}

func stripPackageExtension(filename string) (string, bool) {
	stem, _, ok := extractPackageStem(filename)
	return stem, ok
}

func isExtensionlessPackageAsset(relPath string) bool {
	_, hasKnownExt, ok := extractPackageStem(relPath)
	return ok && !hasKnownExt
}

func isPackageFilename(filename string) bool {
	_, _, ok := extractPackageStem(filename)
	return ok
}

func isISOFilename(filename string) bool {
	lower := strings.ToLower(filename)
	return strings.HasSuffix(lower, ".iso") && len(filename) > 4
}

// packageFamilyKey normalizes a package path into its product family key so unrelated
// binaries in /basket/packages/ (such as lab-setup-amd64-26.12.31) do not override
// the target version of penguins-eggs / eggs-setup packages.
func packageFamilyKey(filename string) string {
	normPath := strings.TrimSpace(strings.ReplaceAll(filename, "\\", "/"))
	baseName := path.Base(normPath)
	stem, _, ok := extractPackageStem(baseName)
	if !ok {
		return ""
	}
	lowerStem := strings.ToLower(stem)
	if lowerStem == "eggs" ||
		strings.HasPrefix(lowerStem, "penguins-eggs") ||
		strings.HasPrefix(lowerStem, "eggs-") ||
		strings.HasPrefix(lowerStem, "eggs_") {
		return packageFamilyEggs
	}

	prefix := lowerStem
	if idx := packageStemVersionPattern.FindStringSubmatchIndex(lowerStem); idx != nil && idx[0] > 0 {
		prefix = lowerStem[:idx[0]]
	}
	rawParts := strings.FieldsFunc(prefix, func(r rune) bool {
		return r == '-' || r == '_'
	})
	for len(rawParts) > 1 && knownPackagePlatformTokens[rawParts[len(rawParts)-1]] {
		rawParts = rawParts[:len(rawParts)-1]
	}
	if len(rawParts) == 0 {
		return ""
	}
	fam := strings.Join(rawParts, "-")
	if fam == "eggs" || fam == "penguins-eggs" || strings.HasPrefix(fam, "eggs-") {
		return packageFamilyEggs
	}
	return fam
}

func parsePackageFilenameVersion(filename string) parsedPackageVersion {
	normPath := strings.TrimSpace(strings.ReplaceAll(filename, "\\", "/"))
	baseName := path.Base(normPath)
	stem, hasKnownExt, ok := extractPackageStem(baseName)
	if !ok || gitDescribePattern.MatchString(stem) || devSuffixPattern.MatchString(stem) {
		return parsedPackageVersion{}
	}
	m := packageStemVersionPattern.FindStringSubmatch(stem)
	if m == nil {
		// Fallback for unversioned executable names inside a versioned directory (e.g. v26.12.23/eggs-setup-amd64)
		if !hasKnownExt {
			dirPart := path.Dir(normPath)
			if dirPart != "." && dirPart != "/" && dirPart != "" {
				segments := strings.Split(dirPart, "/")
				for i := len(segments) - 1; i >= 0; i-- {
					if pv := parseReleaseTagVersion(segments[i]); pv.IsValid() {
						return pv
					}
				}
			}
		}
		return parsedPackageVersion{}
	}
	baseVer := m[1]
	patchRev := m[2]
	rPrefix := m[3]
	numRev := m[4]

	// Treat "-386" as GOARCH=386 architecture suffix rather than package revision 386
	if numRev == "386" && rPrefix == "" && patchRev == "" {
		numRev = ""
	}

	// Reject 3+ digit timestamp snapshots (e.g. 26.12.13-1135)
	if len(numRev) > 2 {
		return parsedPackageVersion{}
	}

	if patchRev != "" {
		return parsedPackageVersion{
			Base: baseVer,
			Rev:  patchRev,
		}
	}
	return parsedPackageVersion{
		Base:      baseVer,
		Rev:       numRev,
		IsAlpineR: rPrefix == "r",
	}
}

func classifyBasketURI(rawURI string) (basketAssetKind, string) {
	rawURI = strings.TrimSpace(rawURI)
	if rawURI == "" {
		return basketKindUnknown, ""
	}
	if qIdx := strings.IndexAny(rawURI, "?#"); qIdx >= 0 {
		rawURI = rawURI[:qIdx]
	}
	unescaped, err := url.PathUnescape(rawURI)
	if err != nil {
		unescaped = rawURI
	}
	if !strings.HasPrefix(unescaped, "/") {
		unescaped = "/" + unescaped
	}
	if strings.HasSuffix(unescaped, "/") {
		return basketKindUnknown, ""
	}
	cleaned := path.Clean(unescaped)
	if strings.Contains(cleaned, "..") {
		return basketKindUnknown, ""
	}

	const pkgPrefix = "/basket/packages/"
	const nakedPrefix = "/basket/isos/naked/"

	switch {
	case strings.HasPrefix(cleaned, pkgPrefix):
		rel := strings.TrimPrefix(cleaned, pkgPrefix)
		base := path.Base(rel)
		if rel == "" || strings.HasPrefix(base, ".") || !isPackageFilename(base) {
			return basketKindUnknown, ""
		}
		return basketKindPackage, rel

	case strings.HasPrefix(cleaned, nakedPrefix):
		rel := strings.TrimPrefix(cleaned, nakedPrefix)
		base := path.Base(rel)
		if rel == "" || strings.HasPrefix(base, ".") || !isISOFilename(base) {
			return basketKindUnknown, ""
		}
		return basketKindNakedISO, rel
	}

	return basketKindUnknown, ""
}

func isBotUserAgent(ua string) bool {
	ua = strings.ToLower(strings.TrimSpace(ua))
	if ua == "" || ua == "-" {
		return false
	}
	for _, tok := range botUserAgentTokens {
		if strings.Contains(ua, tok) {
			return true
		}
	}
	return false
}

func isInitialByteRange(rangeHeader string) bool {
	r := strings.ToLower(strings.TrimSpace(rangeHeader))
	if r == "" || r == "-" {
		return true
	}
	if !strings.HasPrefix(r, "bytes=") {
		return false
	}
	spec := strings.TrimSpace(strings.TrimPrefix(r, "bytes="))
	return strings.HasPrefix(spec, "0-")
}

type parsedBasketEvent struct {
	Timestamp time.Time
	HasTime   bool
	Kind      basketAssetKind
	RelPath   string
	Status    int
	Bytes     int64
	HasRange  bool
}

func parseLogTimestamp(raw string) (time.Time, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "-" {
		return time.Time{}, false
	}
	for _, layout := range []string{
		time.RFC3339,
		"02/Jan/2006:15:04:05 -0700",
	} {
		if t, err := time.Parse(layout, raw); err == nil {
			return t.UTC(), true
		}
	}
	return time.Time{}, false
}

func parseBasketLogLine(line string) (parsedBasketEvent, bool) {
	line = strings.TrimSpace(line)
	if line == "" || !strings.Contains(line, "/basket/") {
		return parsedBasketEvent{}, false
	}

	// 1. Try dedicated privacy-first basket.log format first
	if m := basketCustomLogPattern.FindStringSubmatch(line); m != nil {
		tsRaw, method, statusRaw, bytesRaw, rangeHdr, uri, ua := m[1], m[2], m[3], m[4], m[5], m[6], m[7]
		if method != "GET" || isBotUserAgent(ua) {
			return parsedBasketEvent{}, false
		}
		status, err := strconv.Atoi(statusRaw)
		if err != nil || (status != 200 && status != 206) {
			return parsedBasketEvent{}, false
		}
		var sent int64
		if bytesRaw != "-" {
			sent, _ = strconv.ParseInt(bytesRaw, 10, 64)
		}
		if sent < minBasketDownloadSize {
			return parsedBasketEvent{}, false
		}
		if status == 206 && !isInitialByteRange(rangeHdr) {
			return parsedBasketEvent{}, false
		}
		kind, rel := classifyBasketURI(uri)
		if kind == basketKindUnknown {
			return parsedBasketEvent{}, false
		}
		ts, hasTS := parseLogTimestamp(tsRaw)
		return parsedBasketEvent{
			Timestamp: ts,
			HasTime:   hasTS,
			Kind:      kind,
			RelPath:   rel,
			Status:    status,
			Bytes:     sent,
			HasRange:  true,
		}, true
	}

	// 2. Fallback to standard Apache combined/common access.log format (IP ignored)
	if m := apacheAccessLogPattern.FindStringSubmatch(line); m != nil {
		tsRaw, method, uri, statusRaw, bytesRaw, ua := m[1], m[2], m[3], m[4], m[5], m[6]
		if method != "GET" || isBotUserAgent(ua) {
			return parsedBasketEvent{}, false
		}
		status, err := strconv.Atoi(statusRaw)
		if err != nil || (status != 200 && status != 206) {
			return parsedBasketEvent{}, false
		}
		var sent int64
		if bytesRaw != "-" {
			sent, _ = strconv.ParseInt(bytesRaw, 10, 64)
		}
		if sent < minBasketDownloadSize {
			return parsedBasketEvent{}, false
		}
		kind, rel := classifyBasketURI(uri)
		if kind == basketKindUnknown {
			return parsedBasketEvent{}, false
		}
		ts, hasTS := parseLogTimestamp(tsRaw)
		return parsedBasketEvent{
			Timestamp: ts,
			HasTime:   hasTS,
			Kind:      kind,
			RelPath:   rel,
			Status:    status,
			Bytes:     sent,
			HasRange:  false,
		}, true
	}

	return parsedBasketEvent{}, false
}

type basketLogCursor struct {
	Path   string `json:"path,omitempty"`
	Inode  uint64 `json:"inode,omitempty"`
	Offset int64  `json:"offset,omitempty"`
}

type basketDownloadsState struct {
	SchemaVersion        int             `json:"schema_version,omitempty"`
	UpdatedAt            string          `json:"updated_at,omitempty"`
	FirstBasketLogAt     string          `json:"first_basket_log_at,omitempty"`
	ImportedUpTo         string          `json:"imported_up_to,omitempty"`
	PackagesImportedUpTo string          `json:"packages_imported_up_to,omitempty"`
	NakedImportedUpTo    string          `json:"naked_imported_up_to,omitempty"`
	Packages             map[string]int  `json:"packages"`
	Naked                map[string]int  `json:"naked"`
	LogCursor            basketLogCursor `json:"log_cursor,omitempty"`
}

type BasketStats struct {
	PackagesVersion      string
	PackagesDownloads    int
	HasPackagesDownloads bool
	NakedDownloads       int
	HasNakedDownloads    bool
}

type BasketImportReport struct {
	FilesProcessed   int
	LinesMatched     int
	PackagesImported int
	NakedImported    int
	SkippedOverlap   int
}

type resolvedDiskPackage struct {
	Family  string
	Version parsedPackageVersion
}

type diskBasketSnapshot struct {
	scannedAt          time.Time
	packagesDirFound   bool
	nakedDirFound      bool
	highestPkgByFamily map[string]parsedPackageVersion
	diskPkgsByFamily   map[string][]parsedPackageVersion
	resolvedPkgByRel   map[string]resolvedDiskPackage
	existingPkgRel     map[string]bool
	existingNakedISO   map[string]bool
}

func (s diskBasketSnapshot) hasMatchingDiskPkg(family string, target parsedPackageVersion) bool {
	for _, pv := range s.diskPkgsByFamily[family] {
		if pv.MatchesTarget(target) {
			return true
		}
	}
	return false
}

type BasketTracker struct {
	mu                    sync.Mutex
	statePath             string
	logPath               string
	basketDir             string
	scanTTL               time.Duration
	state                 basketDownloadsState
	stateLoaded           bool
	pendingV2LogBackfill  bool
	legacyPkgImportedUpTo string
	lastLogIno            uint64
	lastLogSize           int64
	hasLogStat            bool
	diskSnap              diskBasketSnapshot
}

func NewBasketTracker(statePath, logPath, basketDir string) *BasketTracker {
	bt := &BasketTracker{
		statePath: strings.TrimSpace(statePath),
		logPath:   strings.TrimSpace(logPath),
		basketDir: strings.TrimSpace(basketDir),
		scanTTL:   defaultBasketScanTTL,
		state: basketDownloadsState{
			SchemaVersion: currentBasketStateSchema,
			Packages:      make(map[string]int),
			Naked:         make(map[string]int),
		},
	}
	_ = bt.loadStateLocked()
	return bt
}

func (bt *BasketTracker) SetBasketDir(dir string) {
	bt.mu.Lock()
	defer bt.mu.Unlock()
	bt.basketDir = strings.TrimSpace(dir)
	bt.diskSnap = diskBasketSnapshot{}
}

func (bt *BasketTracker) SetLogPath(logPath string) {
	bt.mu.Lock()
	defer bt.mu.Unlock()
	bt.logPath = strings.TrimSpace(logPath)
	bt.hasLogStat = false
}

func (bt *BasketTracker) SetScanTTL(ttl time.Duration) {
	bt.mu.Lock()
	defer bt.mu.Unlock()
	if ttl < 0 {
		ttl = 0
	}
	bt.scanTTL = ttl
	bt.diskSnap = diskBasketSnapshot{}
}

func fileInode(fi os.FileInfo) uint64 {
	if fi == nil {
		return 0
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && st != nil {
		return st.Ino
	}
	return 0
}

func preserveDirOwnership(targetPath string) {
	if os.Geteuid() != 0 {
		return
	}
	dirInfo, err := os.Stat(filepath.Dir(targetPath))
	if err != nil {
		return
	}
	if st, ok := dirInfo.Sys().(*syscall.Stat_t); ok && st != nil {
		_ = os.Chown(targetPath, int(st.Uid), int(st.Gid))
	}
}

func (bt *BasketTracker) loadStateLocked() error {
	if bt.statePath == "" {
		bt.state.SchemaVersion = currentBasketStateSchema
		bt.stateLoaded = true
		return nil
	}
	raw, err := os.ReadFile(bt.statePath)
	if err != nil {
		if os.IsNotExist(err) {
			bt.state.SchemaVersion = currentBasketStateSchema
			bt.stateLoaded = true
			return nil
		}
		return err
	}
	var loaded basketDownloadsState
	if err := json.Unmarshal(raw, &loaded); err != nil {
		return err
	}
	if loaded.Packages == nil {
		loaded.Packages = make(map[string]int)
	}
	if loaded.Naked == nil {
		loaded.Naked = make(map[string]int)
	}
	if loaded.SchemaVersion < currentBasketStateSchema {
		// v1 tracked Naked ISOs and traditional .deb/.rpm extensions, but ignored extensionless
		// standalone installer executables (eggs-setup-*). Preserve Naked cutoffs while allowing
		// historical and live-log backfill of extensionless executables without double-counting.
		if loaded.NakedImportedUpTo == "" && loaded.ImportedUpTo != "" {
			loaded.NakedImportedUpTo = loaded.ImportedUpTo
		}
		bt.legacyPkgImportedUpTo = loaded.ImportedUpTo
		if loaded.LogCursor.Offset > 0 {
			bt.pendingV2LogBackfill = true
		}
		loaded.SchemaVersion = currentBasketStateSchema
	} else {
		if loaded.NakedImportedUpTo == "" && loaded.ImportedUpTo != "" {
			loaded.NakedImportedUpTo = loaded.ImportedUpTo
		}
		if loaded.PackagesImportedUpTo == "" && loaded.ImportedUpTo != "" {
			loaded.PackagesImportedUpTo = loaded.ImportedUpTo
		}
	}
	bt.state = loaded
	bt.stateLoaded = true
	return nil
}

func (bt *BasketTracker) saveStateLocked() error {
	if bt.statePath == "" {
		return nil
	}
	dir := filepath.Dir(bt.statePath)
	if err := os.MkdirAll(dir, 0750); err != nil {
		return err
	}
	bt.state.SchemaVersion = currentBasketStateSchema
	bt.state.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	encoded, err := json.MarshalIndent(bt.state, "", "  ")
	if err != nil {
		return err
	}
	encoded = append(encoded, '\n')

	tmpPath := bt.statePath + ".tmp"
	if err := os.WriteFile(tmpPath, encoded, 0640); err != nil {
		return err
	}
	preserveDirOwnership(tmpPath)
	return os.Rename(tmpPath, bt.statePath)
}

func (bt *BasketTracker) fullAssetDiskPath(kind basketAssetKind, relPath string) string {
	if bt.basketDir == "" || relPath == "" {
		return ""
	}
	sub := ""
	switch kind {
	case basketKindPackage:
		sub = "packages"
	case basketKindNakedISO:
		sub = filepath.Join("isos", "naked")
	default:
		return ""
	}
	return filepath.Join(bt.basketDir, sub, filepath.FromSlash(relPath))
}

func (bt *BasketTracker) shouldCountPartialWithoutRange(kind basketAssetKind, relPath string, sentBytes int64) bool {
	fullPath := bt.fullAssetDiskPath(kind, relPath)
	if fullPath == "" {
		return false
	}
	fi, err := os.Stat(fullPath)
	if err != nil || fi.Size() <= 0 {
		return false
	}
	// Accept Range: bytes=0- full-file transfers logged in standard Apache combined format
	return sentBytes >= (fi.Size()*9)/10
}

func (bt *BasketTracker) recordEventLocked(ev parsedBasketEvent, fromLiveBasketLog bool) bool {
	if ev.Status == 206 && !ev.HasRange {
		if !bt.shouldCountPartialWithoutRange(ev.Kind, ev.RelPath, ev.Bytes) {
			return false
		}
	}
	switch ev.Kind {
	case basketKindPackage:
		bt.state.Packages[ev.RelPath]++
	case basketKindNakedISO:
		bt.state.Naked[ev.RelPath]++
	default:
		return false
	}

	if fromLiveBasketLog && ev.HasTime {
		tsStr := ev.Timestamp.UTC().Format(time.RFC3339)
		if bt.state.FirstBasketLogAt == "" || tsStr < bt.state.FirstBasketLogAt {
			bt.state.FirstBasketLogAt = tsStr
		}
	}
	return true
}

func (bt *BasketTracker) ingestFileRangeLocked(filePath string, startOffset int64) (int64, bool, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return startOffset, false, err
	}
	defer f.Close()

	if startOffset > 0 {
		if _, err := f.Seek(startOffset, io.SeekStart); err != nil {
			return startOffset, false, err
		}
	}

	reader := bufio.NewReaderSize(f, 64*1024)
	curOffset := startOffset
	changed := false

	for {
		chunk, readErr := reader.ReadBytes('\n')
		if len(chunk) > 0 {
			// Only consume complete newline-terminated lines so concurrent Apache writes are never split
			if chunk[len(chunk)-1] == '\n' {
				curOffset += int64(len(chunk))
				line := string(bytes.TrimRight(chunk, "\r\n"))
				if ev, ok := parseBasketLogLine(line); ok {
					if bt.recordEventLocked(ev, true) {
						changed = true
					}
				}
			}
		}
		if readErr != nil {
			if readErr == io.EOF {
				break
			}
			return curOffset, changed, readErr
		}
	}

	return curOffset, changed, nil
}

func (bt *BasketTracker) ingestExtensionlessPackagesRangeLocked(filePath string, maxOffset int64) bool {
	if maxOffset <= 0 {
		return false
	}
	f, err := os.Open(filePath)
	if err != nil {
		return false
	}
	defer f.Close()

	reader := bufio.NewReaderSize(io.LimitReader(f, maxOffset), 64*1024)
	changed := false
	for {
		chunk, readErr := reader.ReadBytes('\n')
		if len(chunk) > 0 && chunk[len(chunk)-1] == '\n' {
			line := string(bytes.TrimRight(chunk, "\r\n"))
			if ev, ok := parseBasketLogLine(line); ok && ev.Kind == basketKindPackage && isExtensionlessPackageAsset(ev.RelPath) {
				if bt.recordEventLocked(ev, true) {
					changed = true
				}
			}
		}
		if readErr != nil {
			break
		}
	}
	return changed
}

// Sync ingests any newly appended lines from basket.log and reports whether
// recorded download counters changed.
func (bt *BasketTracker) Sync() bool {
	bt.mu.Lock()
	defer bt.mu.Unlock()

	if !bt.stateLoaded {
		_ = bt.loadStateLocked()
	}
	return bt.syncLogLocked()
}

func (bt *BasketTracker) syncLogLocked() bool {
	if bt.logPath == "" {
		return false
	}
	fi, err := os.Stat(bt.logPath)
	if err != nil {
		return false
	}

	ino := fileInode(fi)
	size := fi.Size()

	// Fast path: unchanged file inode & byte size (when no v1->v2 backfill is pending)
	if !bt.pendingV2LogBackfill && bt.hasLogStat && bt.lastLogIno == ino && bt.lastLogSize == size &&
		bt.state.LogCursor.Path == bt.logPath && bt.state.LogCursor.Inode == ino && bt.state.LogCursor.Offset == size {
		return false
	}

	cur := bt.state.LogCursor
	if cur.Path != bt.logPath {
		cur = basketLogCursor{Path: bt.logPath}
		bt.pendingV2LogBackfill = false
	}

	stateDirty := false
	countsChanged := false

	if bt.pendingV2LogBackfill {
		bt.pendingV2LogBackfill = false
		stateDirty = true
		if cur.Inode == ino && cur.Offset > 0 {
			limit := cur.Offset
			if size < limit {
				limit = size
			}
			if bt.ingestExtensionlessPackagesRangeLocked(bt.logPath, limit) {
				countsChanged = true
			}
			rotatedPath := bt.logPath + ".1"
			if rotInfo, rotErr := os.Stat(rotatedPath); rotErr == nil && fileInode(rotInfo) != ino {
				if bt.ingestExtensionlessPackagesRangeLocked(rotatedPath, rotInfo.Size()) {
					countsChanged = true
				}
			}
		} else if cur.Inode != 0 && cur.Inode != ino && cur.Offset > 0 {
			rotatedPath := bt.logPath + ".1"
			if rotInfo, rotErr := os.Stat(rotatedPath); rotErr == nil && fileInode(rotInfo) == cur.Inode {
				limit := cur.Offset
				if rotInfo.Size() < limit {
					limit = rotInfo.Size()
				}
				if bt.ingestExtensionlessPackagesRangeLocked(rotatedPath, limit) {
					countsChanged = true
				}
			}
		}
	}

	// Detect logrotate or truncation
	if cur.Inode != 0 && (cur.Inode != ino || size < cur.Offset) {
		// If logrotate moved basket.log -> basket.log.1, drain any unread tail from basket.log.1 first
		if cur.Inode != ino {
			rotatedPath := bt.logPath + ".1"
			if rotInfo, rotErr := os.Stat(rotatedPath); rotErr == nil && fileInode(rotInfo) == cur.Inode && rotInfo.Size() > cur.Offset {
				if _, changed, _ := bt.ingestFileRangeLocked(rotatedPath, cur.Offset); changed {
					stateDirty = true
					countsChanged = true
				}
			}
		}
		cur.Inode = ino
		cur.Offset = 0
		stateDirty = true
	}

	if cur.Inode == 0 {
		cur.Inode = ino
	}

	if size > cur.Offset {
		newOffset, changed, ingestErr := bt.ingestFileRangeLocked(bt.logPath, cur.Offset)
		if ingestErr == nil && newOffset != cur.Offset {
			cur.Offset = newOffset
			stateDirty = true
		}
		if changed {
			stateDirty = true
			countsChanged = true
		}
	}

	bt.state.LogCursor = cur
	bt.lastLogIno = ino
	bt.lastLogSize = cur.Offset
	bt.hasLogStat = true

	if stateDirty {
		_ = bt.saveStateLocked()
	}
	return countsChanged
}

// walkFollowSymlinks traverses rootDir while resolving symlinks to files and subdirectories
// (matching Apache "Options FollowSymLinks") and preventing symlink cycles.
func walkFollowSymlinks(rootDir string, visitFile func(relSlash, absPath string)) bool {
	rootInfo, err := os.Stat(rootDir)
	if err != nil || !rootInfo.IsDir() {
		return false
	}

	visitedDirs := make(map[string]bool)
	if realRoot, err := filepath.EvalSymlinks(rootDir); err == nil {
		visitedDirs[realRoot] = true
	} else {
		visitedDirs[rootDir] = true
	}

	var walkDir func(absDir, relPrefix string)
	walkDir = func(absDir, relPrefix string) {
		entries, err := os.ReadDir(absDir)
		if err != nil {
			return
		}
		for _, entry := range entries {
			name := entry.Name()
			if strings.HasPrefix(name, ".") {
				continue
			}
			fullPath := filepath.Join(absDir, name)
			relSlash := name
			if relPrefix != "" {
				relSlash = relPrefix + "/" + name
			}

			mode := entry.Type()
			if mode&fs.ModeSymlink != 0 {
				targetInfo, statErr := os.Stat(fullPath)
				if statErr != nil {
					continue
				}
				if targetInfo.IsDir() {
					realTarget, evalErr := filepath.EvalSymlinks(fullPath)
					if evalErr != nil || visitedDirs[realTarget] {
						continue
					}
					visitedDirs[realTarget] = true
					walkDir(fullPath, relSlash)
					continue
				}
				if targetInfo.Mode().IsRegular() {
					visitFile(relSlash, fullPath)
				}
				continue
			}

			if entry.IsDir() {
				if realSub, evalErr := filepath.EvalSymlinks(fullPath); evalErr == nil {
					if visitedDirs[realSub] {
						continue
					}
					visitedDirs[realSub] = true
				}
				walkDir(fullPath, relSlash)
				continue
			}

			if mode.IsRegular() {
				visitFile(relSlash, fullPath)
			}
		}
	}

	walkDir(rootDir, "")
	return true
}

func (bt *BasketTracker) refreshDiskSnapshotLocked(now time.Time) diskBasketSnapshot {
	if bt.basketDir == "" {
		return diskBasketSnapshot{}
	}
	if !bt.diskSnap.scannedAt.IsZero() && bt.scanTTL > 0 && now.Sub(bt.diskSnap.scannedAt) < bt.scanTTL {
		return bt.diskSnap
	}

	snap := diskBasketSnapshot{
		scannedAt:          now,
		highestPkgByFamily: make(map[string]parsedPackageVersion),
		diskPkgsByFamily:   make(map[string][]parsedPackageVersion),
		resolvedPkgByRel:   make(map[string]resolvedDiskPackage),
		existingPkgRel:     make(map[string]bool),
		existingNakedISO:   make(map[string]bool),
	}

	pkgRoot := filepath.Join(bt.basketDir, "packages")
	snap.packagesDirFound = walkFollowSymlinks(pkgRoot, func(relSlash, absPath string) {
		base := path.Base(relSlash)
		if !isPackageFilename(base) {
			return
		}
		snap.existingPkgRel[relSlash] = true
		family := packageFamilyKey(relSlash)
		pv := parsePackageFilenameVersion(relSlash)
		if !pv.IsValid() {
			// Resolve symlink target filename if an unversioned symlink points to a versioned binary
			if realPath, err := filepath.EvalSymlinks(absPath); err == nil {
				targetBase := filepath.Base(realPath)
				pv = parsePackageFilenameVersion(targetBase)
				if family == "" {
					family = packageFamilyKey(targetBase)
				}
			}
		}
		if family != "" && pv.IsValid() {
			snap.resolvedPkgByRel[relSlash] = resolvedDiskPackage{
				Family:  family,
				Version: pv,
			}
			snap.diskPkgsByFamily[family] = append(snap.diskPkgsByFamily[family], pv)
			if isNewerPackageTarget(pv, snap.highestPkgByFamily[family]) {
				snap.highestPkgByFamily[family] = pv
			}
		}
	})

	nakedRoot := filepath.Join(bt.basketDir, "isos", "naked")
	snap.nakedDirFound = walkFollowSymlinks(nakedRoot, func(relSlash, _ string) {
		if isISOFilename(path.Base(relSlash)) {
			snap.existingNakedISO[relSlash] = true
		}
	})

	bt.diskSnap = snap
	return snap
}

func resolvePackageFamilyAndVersion(relPath string, snap diskBasketSnapshot) (string, parsedPackageVersion) {
	fam := packageFamilyKey(relPath)
	pv := parsePackageFilenameVersion(relPath)
	if snap.resolvedPkgByRel != nil {
		if resolved, ok := snap.resolvedPkgByRel[relPath]; ok {
			if fam == "" {
				fam = resolved.Family
			}
			if !pv.IsValid() {
				pv = resolved.Version
			}
		}
	}
	return fam, pv
}

func (bt *BasketTracker) hasMatchingRecordedPkgLocked(family string, target parsedPackageVersion, snap diskBasketSnapshot) bool {
	for relPath, count := range bt.state.Packages {
		if count <= 0 {
			continue
		}
		fam, pv := resolvePackageFamilyAndVersion(relPath, snap)
		if fam == family && pv.MatchesTarget(target) {
			return true
		}
	}
	return false
}

func (bt *BasketTracker) Stats(latestReleaseVersion string) BasketStats {
	bt.mu.Lock()
	defer bt.mu.Unlock()

	if !bt.stateLoaded {
		_ = bt.loadStateLocked()
	}
	bt.syncLogLocked()

	now := time.Now()
	snap := bt.refreshDiskSnapshotLocked(now)

	// 1. Determine target latest version for penguins-eggs / eggs-setup packages,
	// isolated from any companion tools in /basket/packages/ (e.g. lab-setup-*).
	eggsHighestDisk := snap.highestPkgByFamily[packageFamilyEggs]
	targetEggsVer := parseReleaseTagVersion(latestReleaseVersion)
	if isNewerPackageTarget(eggsHighestDisk, targetEggsVer) {
		targetEggsVer = eggsHighestDisk
	} else if targetEggsVer.IsValid() && snap.packagesDirFound && eggsHighestDisk.IsValid() &&
		eggsHighestDisk.Base == targetEggsVer.Base &&
		!snap.hasMatchingDiskPkg(packageFamilyEggs, targetEggsVer) &&
		!bt.hasMatchingRecordedPkgLocked(packageFamilyEggs, targetEggsVer, snap) {
		targetEggsVer = eggsHighestDisk
	}
	if !targetEggsVer.IsValid() {
		for relPath := range bt.state.Packages {
			fam, pv := resolvePackageFamilyAndVersion(relPath, snap)
			if fam == packageFamilyEggs && isNewerPackageTarget(pv, targetEggsVer) {
				targetEggsVer = pv
			}
		}
	}

	var stats BasketStats
	if targetEggsVer.IsValid() {
		stats.PackagesVersion = targetEggsVer.TagString()
	}

	for relPath, count := range bt.state.Packages {
		if count <= 0 {
			continue
		}
		fam, pv := resolvePackageFamilyAndVersion(relPath, snap)
		switch {
		case fam == packageFamilyEggs:
			if targetEggsVer.IsValid() && pv.MatchesTarget(targetEggsVer) {
				stats.PackagesDownloads += count
			}
		case fam != "" && snap.packagesDirFound:
			if famTarget, ok := snap.highestPkgByFamily[fam]; ok && pv.IsValid() && pv.MatchesTarget(famTarget) {
				stats.PackagesDownloads += count
			} else if !pv.IsValid() && snap.existingPkgRel[relPath] {
				stats.PackagesDownloads += count
			}
		}
	}

	if stats.PackagesDownloads > 0 {
		stats.HasPackagesDownloads = true
	} else if targetEggsVer.IsValid() && snap.packagesDirFound && snap.hasMatchingDiskPkg(packageFamilyEggs, targetEggsVer) {
		stats.HasPackagesDownloads = true
	}

	// 2. Sum downloads only for Naked ISOs that currently exist on disk
	if snap.nakedDirFound {
		stats.HasNakedDownloads = len(snap.existingNakedISO) > 0
		for relPath := range snap.existingNakedISO {
			if count := bt.state.Naked[relPath]; count > 0 {
				stats.NakedDownloads += count
			}
		}
	}

	return stats
}

type basketImportCutoffs struct {
	hasPkgPrevCut          bool
	pkgPrevCut             time.Time
	hasLegacyKnownExtCut   bool
	legacyKnownExtCut      time.Time
	hasNakedPrevCut        bool
	nakedPrevCut           time.Time
	hasLiveCut             bool
	liveCut                time.Time
	hasMaxPkgTime          bool
	maxPkgTime             time.Time
	hasMaxNakedTime        bool
	maxNakedTime           time.Time
}

// ImportApacheLogs imports historical installer/package and Naked ISO downloads from one or more
// Apache access log files (plain text or .gz), without storing any IP addresses.
// Timestamp boundaries avoid duplicating events across repeated runs or active basket.log tracking.
func (bt *BasketTracker) ImportApacheLogs(logPaths []string) (BasketImportReport, error) {
	bt.mu.Lock()
	defer bt.mu.Unlock()

	if !bt.stateLoaded {
		if err := bt.loadStateLocked(); err != nil {
			return BasketImportReport{}, err
		}
	}
	// Sync active basket.log first so FirstBasketLogAt (and any v1->v2 backfill) is accurate before importing access.log
	bt.syncLogLocked()

	var cut basketImportCutoffs
	if bt.state.PackagesImportedUpTo != "" {
		if t, err := time.Parse(time.RFC3339, bt.state.PackagesImportedUpTo); err == nil {
			cut.pkgPrevCut = t.UTC()
			cut.hasPkgPrevCut = true
			cut.maxPkgTime = cut.pkgPrevCut
			cut.hasMaxPkgTime = true
		}
	}
	if bt.legacyPkgImportedUpTo != "" {
		if t, err := time.Parse(time.RFC3339, bt.legacyPkgImportedUpTo); err == nil {
			cut.legacyKnownExtCut = t.UTC()
			cut.hasLegacyKnownExtCut = true
		}
	}
	if bt.state.NakedImportedUpTo != "" {
		if t, err := time.Parse(time.RFC3339, bt.state.NakedImportedUpTo); err == nil {
			cut.nakedPrevCut = t.UTC()
			cut.hasNakedPrevCut = true
			cut.maxNakedTime = cut.nakedPrevCut
			cut.hasMaxNakedTime = true
		}
	}
	if bt.state.FirstBasketLogAt != "" {
		if t, err := time.Parse(time.RFC3339, bt.state.FirstBasketLogAt); err == nil {
			cut.liveCut = t.UTC()
			cut.hasLiveCut = true
		}
	}

	var report BasketImportReport
	for _, p := range logPaths {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if err := bt.importSingleLogFileLocked(p, &cut, &report); err != nil {
			return report, fmt.Errorf("%s: %w", p, err)
		}
		report.FilesProcessed++
	}

	if cut.hasMaxPkgTime {
		bt.state.PackagesImportedUpTo = cut.maxPkgTime.UTC().Format(time.RFC3339)
	}
	if cut.hasMaxNakedTime {
		bt.state.NakedImportedUpTo = cut.maxNakedTime.UTC().Format(time.RFC3339)
	}
	switch {
	case cut.hasMaxPkgTime && cut.hasMaxNakedTime:
		if cut.maxPkgTime.After(cut.maxNakedTime) {
			bt.state.ImportedUpTo = bt.state.PackagesImportedUpTo
		} else {
			bt.state.ImportedUpTo = bt.state.NakedImportedUpTo
		}
	case cut.hasMaxPkgTime:
		bt.state.ImportedUpTo = bt.state.PackagesImportedUpTo
	case cut.hasMaxNakedTime:
		bt.state.ImportedUpTo = bt.state.NakedImportedUpTo
	}

	if report.FilesProcessed > 0 {
		bt.legacyPkgImportedUpTo = ""
	}
	if report.PackagesImported > 0 || report.NakedImported > 0 || cut.hasMaxPkgTime || cut.hasMaxNakedTime || report.FilesProcessed > 0 {
		if err := bt.saveStateLocked(); err != nil {
			return report, err
		}
	}

	return report, nil
}

func (bt *BasketTracker) importSingleLogFileLocked(
	filePath string,
	cut *basketImportCutoffs,
	report *BasketImportReport,
) error {
	f, err := os.Open(filePath)
	if err != nil {
		return err
	}
	defer f.Close()

	var r io.Reader = f
	if strings.HasSuffix(strings.ToLower(filePath), ".gz") {
		gz, gzErr := gzip.NewReader(f)
		if gzErr != nil {
			return gzErr
		}
		defer gz.Close()
		r = gz
	}

	reader := bufio.NewReaderSize(r, 128*1024)
	for {
		lineBytes, readErr := reader.ReadBytes('\n')
		if len(lineBytes) > 0 {
			line := string(bytes.TrimRight(lineBytes, "\r\n"))
			if ev, ok := parseBasketLogLine(line); ok {
				report.LinesMatched++
				if ev.HasTime {
					if cut.hasLiveCut && !ev.Timestamp.Before(cut.liveCut) {
						report.SkippedOverlap++
						goto nextLine
					}
					switch ev.Kind {
					case basketKindPackage:
						if cut.hasPkgPrevCut && !ev.Timestamp.After(cut.pkgPrevCut) {
							report.SkippedOverlap++
							goto nextLine
						}
						if !cut.hasPkgPrevCut && cut.hasLegacyKnownExtCut &&
							!isExtensionlessPackageAsset(ev.RelPath) && !ev.Timestamp.After(cut.legacyKnownExtCut) {
							report.SkippedOverlap++
							goto nextLine
						}
						if !cut.hasMaxPkgTime || ev.Timestamp.After(cut.maxPkgTime) {
							cut.maxPkgTime = ev.Timestamp
							cut.hasMaxPkgTime = true
						}
					case basketKindNakedISO:
						if cut.hasNakedPrevCut && !ev.Timestamp.After(cut.nakedPrevCut) {
							report.SkippedOverlap++
							goto nextLine
						}
						if !cut.hasMaxNakedTime || ev.Timestamp.After(cut.maxNakedTime) {
							cut.maxNakedTime = ev.Timestamp
							cut.hasMaxNakedTime = true
						}
					}
				}
				if bt.recordEventLocked(ev, false) {
					switch ev.Kind {
					case basketKindPackage:
						report.PackagesImported++
					case basketKindNakedISO:
						report.NakedImported++
					}
				}
			}
		}
	nextLine:
		if readErr != nil {
			if readErr == io.EOF {
				break
			}
			return readErr
		}
	}

	return nil
}
