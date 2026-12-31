package main

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Rhythmicc/Egresscope/clients/core/gatewaypanel"
)

type ruleSetCatalog struct {
	Version  int           `json:"version"`
	RuleSets []ruleSetItem `json:"ruleSets"`
}

type ruleSetItem struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	URL      string `json:"url"`
	Behavior string `json:"behavior"`
	Format   string `json:"format"`
	Enabled  *bool  `json:"enabled"`
}

func main() {
	catalogPath := flag.String("catalog", filepath.Join("..", "..", "shared", "default-rule-sets.json"), "path to default-rule-sets.json")
	outDir := flag.String("out", filepath.Join("..", "..", "shared", "surge-rulesets"), "output directory for Surge .list files")
	localCacheDir := flag.String("cache-dir", "", "optional local Mihomo ruleset cache directory containing egresscope-<sha1>.mrs")
	flag.Parse()

	rawCatalog, err := os.ReadFile(*catalogPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "read catalog %s: %v\n", *catalogPath, err)
		os.Exit(1)
	}
	var cat ruleSetCatalog
	if err := json.Unmarshal(rawCatalog, &cat); err != nil {
		fmt.Fprintf(os.Stderr, "parse catalog: %v\n", err)
		os.Exit(1)
	}
	if err := os.MkdirAll(*outDir, 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "mkdir %s: %v\n", *outDir, err)
		os.Exit(1)
	}

	client := &http.Client{Timeout: 30 * time.Second}
	generated := 0

	for _, item := range cat.RuleSets {
		if item.Enabled != nil && !*item.Enabled {
			continue
		}
		var rawBytes []byte
		if strings.TrimSpace(*localCacheDir) != "" {
			rawBytes = tryReadLocalCache(*localCacheDir, item.ID, item.URL, item.Format)
		}
		if len(rawBytes) == 0 {
			var fetchErr error
			for attempt := 1; attempt <= 3; attempt++ {
				rawBytes, fetchErr = downloadURL(client, item.URL)
				if fetchErr == nil && len(rawBytes) > 0 {
					break
				}
				time.Sleep(time.Duration(attempt) * time.Second)
			}
			if fetchErr != nil || len(rawBytes) == 0 {
				fmt.Fprintf(os.Stderr, "download %s (%s): %v\n", item.ID, item.URL, fetchErr)
				os.Exit(1)
			}
		}

		kind, converted, err := gatewaypanel.ConvertRuleSetToSurge(rawBytes, item.Behavior, item.Format)
		if err != nil {
			fmt.Fprintf(os.Stderr, "convert %s (%s/%s): %v\n", item.ID, item.Behavior, item.Format, err)
			os.Exit(1)
		}

		targetPath := filepath.Join(*outDir, item.ID+".list")
		if err := os.WriteFile(targetPath, []byte(converted), 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "write %s: %v\n", targetPath, err)
			os.Exit(1)
		}
		lineCount := strings.Count(converted, "\n")
		fmt.Printf("OK %-18s %-10s lines=%-6d bytes=%d\n", item.ID, kind, lineCount, len(converted))
		generated++
	}
	fmt.Printf("Generated %d Surge rule-sets in %s\n", generated, *outDir)
}

func tryReadLocalCache(cacheDir, id, rawURL, fmtName string) []byte {
	ext := ".txt"
	switch strings.ToLower(strings.TrimSpace(fmtName)) {
	case "mrs":
		ext = ".mrs"
	case "yaml":
		ext = ".yaml"
	}
	for _, key := range []string{id, rawURL} {
		if key == "" {
			continue
		}
		sum := sha1.Sum([]byte(key))
		hash := hex.EncodeToString(sum[:])[:12]
		for _, prefix := range []string{"egresscope-", "ssslab-"} {
			p := filepath.Join(cacheDir, prefix+hash+ext)
			if b, err := os.ReadFile(p); err == nil && len(b) > 0 {
				return b
			}
		}
	}
	return nil
}

func downloadURL(client *http.Client, rawURL string) ([]byte, error) {
	req, err := http.NewRequest(http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Egresscope-SurgeRuleGen/1.0")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 16*1024*1024))
}
