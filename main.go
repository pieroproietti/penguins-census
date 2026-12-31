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
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

func resetCensusData(dataPath string) error {
	fi, err := os.Stat(dataPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if fi.IsDir() {
		entries, err := os.ReadDir(dataPath)
		if err != nil {
			return err
		}
		for _, e := range entries {
			if !e.IsDir() {
				filePath := filepath.Join(dataPath, e.Name())
				if err := os.Truncate(filePath, 0); err != nil {
					return err
				}
			}
		}
		return nil
	}
	return os.Truncate(dataPath, 0)
}

func collectImportLogPaths(first string, extraArgs []string) []string {
	var paths []string
	seen := make(map[string]bool)
	add := func(raw string) {
		for _, part := range strings.Split(raw, ",") {
			p := strings.TrimSpace(part)
			if p != "" && !seen[p] {
				seen[p] = true
				paths = append(paths, p)
			}
		}
	}
	add(first)
	for _, arg := range extraArgs {
		add(arg)
	}
	return paths
}

func main() {
	defaultAddr := os.Getenv("CENSUS_ADDR")
	if defaultAddr == "" {
		defaultAddr = "127.0.0.1:8080"
	}
	defaultCommDir := os.Getenv("CENSUS_COMMUNITY_DIR")
	defaultBasketPath := os.Getenv("CENSUS_BASKET_DIR")
	if defaultBasketPath == "" {
		defaultBasketPath = defaultBasketDir
	}
	defaultBasketLog := os.Getenv("CENSUS_BASKET_LOG")

	addr := flag.String("addr", defaultAddr, "HTTP listen address (env CENSUS_ADDR)")
	dataPath := flag.String("data", "/var/lib/penguins-census/census.jsonl", "Path to census JSONL file or directory")
	mmdbPath := flag.String("mmdb", "/var/lib/penguins-census/dbip-country.mmdb", "Path to GeoIP MMDB file")
	communityDir := flag.String("community-dir", defaultCommDir, "Directory to store community profiles (default: <dataDir>/community)")
	basketDir := flag.String("basket-dir", defaultBasketPath, "Path to local /basket root directory (env CENSUS_BASKET_DIR)")
	basketLog := flag.String("basket-log", defaultBasketLog, "Path to Apache basket download log (default: <dataDir>/basket.log)")
	importLog := flag.String("import-log", "", "Import historical basket downloads from Apache access.log / .gz file(s) and exit")
	reset := flag.Bool("reset", false, "Reset (truncate) all census counts and exit")
	top := flag.Bool("top", false, "Print top 10 unique sysinstall rankings and exit")
	report := flag.Bool("report", false, "Print full census markdown report to terminal and exit")
	issueToken := flag.String("issue-token", "", "Generate or rotate author token for <author-id> and print to stdout")
	flag.Parse()

	if *reset {
		if err := resetCensusData(*dataPath); err != nil {
			log.Fatalf("failed to reset census data (%s): %v", *dataPath, err)
		}
		fmt.Printf("Census data reset: %s\n", *dataPath)
		return
	}

	if *importLog != "" {
		logPaths := collectImportLogPaths(*importLog, flag.Args())
		srv := NewCensusServer(*dataPath, "")
		if *basketDir != "" {
			srv.SetBasketDir(*basketDir)
		}
		if *basketLog != "" {
			srv.SetBasketLogPath(*basketLog)
		}
		defer srv.Close()

		rep, err := srv.ImportApacheLogs(logPaths)
		if err != nil {
			log.Fatalf("failed to import Apache log(s): %v", err)
		}
		stats := srv.BasketStats("")
		fmt.Printf(
			"Imported %d package download(s) and %d Naked ISO download(s) from %d file(s) (skipped %d overlapping line(s)).\nActive counts: packages=%d (%s), naked=%d\n",
			rep.PackagesImported, rep.NakedImported, rep.FilesProcessed, rep.SkippedOverlap,
			stats.PackagesDownloads, stats.PackagesVersion, stats.NakedDownloads,
		)
		return
	}

	if *top {
		summary, err := loadCensusSummary(*dataPath)
		if err != nil {
			log.Fatalf("failed to read census data (%s): %v", *dataPath, err)
		}
		var buf bytes.Buffer
		writeMarkdownTopInstallations(&buf, summary.TopInstallations)
		fmt.Print(buf.String())
		return
	}

	if *report {
		summary, err := loadCensusSummary(*dataPath)
		if err != nil {
			log.Fatalf("failed to read census data (%s): %v", *dataPath, err)
		}
		fmt.Print(renderTextSummary(summary))
		return
	}

	if *issueToken != "" {
		srv := NewCensusServer(*dataPath, *mmdbPath)
		if *communityDir != "" {
			srv.SetCommunityDir(*communityDir)
		}
		rawToken, err := srv.IssueAuthorToken(*issueToken)
		if err != nil {
			log.Fatalf("failed to issue token for author '%s': %v", *issueToken, err)
		}
		fmt.Printf("Issued author token for '%s':\n%s\n", *issueToken, rawToken)
		return
	}

	srv := NewCensusServer(*dataPath, *mmdbPath)
	if *communityDir != "" {
		srv.SetCommunityDir(*communityDir)
	}
	if *basketDir != "" {
		srv.SetBasketDir(*basketDir)
	}
	if *basketLog != "" {
		srv.SetBasketLogPath(*basketLog)
	}
	defer srv.Close()

	log.Printf("penguins-census listening on %s (data=%s, mmdb=%s, community=%s)", *addr, *dataPath, *mmdbPath, srv.getCommunityDir())
	if err := http.ListenAndServe(*addr, srv); err != nil {
		log.Fatalf("server error: %v", err)
	}
}
