// Command vsixget downloads VSIX packages from the Visual Studio Code
// Marketplace for a list of extension IDs.
//
// It uses only the Go standard library.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// version is stamped at build time via -ldflags "-X main.version=...".
var version = "dev"

// queryURL is a variable so tests can point it at a fake server.
var queryURL = "https://marketplace.visualstudio.com/_apis/public/gallery/extensionquery"

const (
	apiAccept     = "application/json;api-version=3.0-preview.1"
	vsixAssetType = "Microsoft.VisualStudio.Services.VSIXPackage"

	// Version property marking a pre-release version.
	preReleaseKey = "Microsoft.VisualStudio.Code.PreRelease"

	// extensionquery criterion filter types.
	filterExtensionName      = 7
	filterInstallationTarget = 8

	// extensionquery response detail flags.
	flagIncludeVersions          = 0x1
	flagIncludeVersionProperties = 0x10
	flagIncludeAssetURI          = 0x80
)

// universal names the platform-independent build; the marketplace represents
// it as a version entry without a targetPlatform.
const universal = "universal"

var defaultPlatforms = []string{universal, "web", "linux-x64", "win32-x64"}

// knownPlatforms are the target platform identifiers the marketplace uses,
// plus "universal". Validating against them turns a typo in -platforms into
// an error instead of a silently incomplete mirror.
var knownPlatforms = []string{
	universal, "web",
	"win32-x64", "win32-arm64", "win32-ia32",
	"linux-x64", "linux-arm64", "linux-armhf",
	"alpine-x64", "alpine-arm64",
	"darwin-x64", "darwin-arm64",
}

type queryRequest struct {
	Filters []queryFilter `json:"filters"`
	Flags   int           `json:"flags"`
}

type queryFilter struct {
	Criteria   []queryCriterion `json:"criteria"`
	PageNumber int              `json:"pageNumber"`
	PageSize   int              `json:"pageSize"`
}

type queryCriterion struct {
	FilterType int    `json:"filterType"`
	Value      string `json:"value"`
}

type queryResponse struct {
	Results []struct {
		Extensions []extension `json:"extensions"`
	} `json:"results"`
}

type extension struct {
	Publisher struct {
		PublisherName string `json:"publisherName"`
	} `json:"publisher"`
	ExtensionName string       `json:"extensionName"`
	Versions      []extVersion `json:"versions"`
}

type extVersion struct {
	Version          string     `json:"version"`
	TargetPlatform   string     `json:"targetPlatform"`
	AssetURI         string     `json:"assetUri"`
	FallbackAssetURI string     `json:"fallbackAssetUri"`
	Properties       []property `json:"properties"`
}

type property struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

func (v extVersion) preRelease() bool {
	for _, p := range v.Properties {
		if p.Key == preReleaseKey && strings.EqualFold(p.Value, "true") {
			return true
		}
	}
	return false
}

func (v extVersion) platform() string {
	if v.TargetPlatform == "" || v.TargetPlatform == universal {
		return universal
	}
	return v.TargetPlatform
}

// parseList reads extension IDs (publisher.extension), one per line.
// Blank lines and # comments (whole-line or trailing) are ignored, and
// duplicate IDs are dropped.
func parseList(r io.Reader, name string) ([]string, error) {
	var (
		ids  []string
		seen = make(map[string]bool)
		sc   = bufio.NewScanner(r)
		line int
	)
	for sc.Scan() {
		line++
		text := sc.Text()
		if i := strings.Index(text, "#"); i >= 0 {
			text = text[:i]
		}
		id := strings.TrimSpace(text)
		if id == "" {
			continue
		}
		if !validID(id) {
			return nil, fmt.Errorf("%s:%d: %q is not a valid extension ID (expected publisher.extension)", name, line, id)
		}
		key := strings.ToLower(id)
		if seen[key] {
			continue
		}
		seen[key] = true
		ids = append(ids, id)
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("reading %s: %w", name, err)
	}
	return ids, nil
}

func validID(id string) bool {
	dot := strings.Index(id, ".")
	return dot > 0 && dot < len(id)-1 && !strings.ContainsAny(id, " \t\"'/\\")
}

func parsePlatforms(s string) ([]string, error) {
	var platforms []string
	seen := make(map[string]bool)
	for _, p := range strings.Split(s, ",") {
		p = strings.TrimSpace(p)
		if p == "" || seen[p] {
			continue
		}
		if !slices.Contains(knownPlatforms, p) {
			return nil, fmt.Errorf("unknown target platform %q (valid: %s)", p, strings.Join(knownPlatforms, ", "))
		}
		seen[p] = true
		platforms = append(platforms, p)
	}
	if len(platforms) == 0 {
		return nil, errors.New("no target platforms given")
	}
	return platforms, nil
}

// latestStable returns the extension's newest stable version string across
// all target platforms. The marketplace lists versions newest first, which is
// the ordering contract VS Code's own gallery client relies on.
func latestStable(versions []extVersion) (string, bool) {
	for _, v := range versions {
		if !v.preRelease() {
			return v.Version, true
		}
	}
	return "", false
}

// pickVersion returns the entry for the given target platform at exactly the
// given version. Anchoring on the latest stable version (rather than taking
// each platform's newest entry independently) prevents downloading obsolete
// builds for platforms an extension stopped publishing — e.g. the years-old
// universal packages of extensions that later went platform-specific. This
// matches VS Code, which derives an extension's target platforms from its
// latest version only.
func pickVersion(versions []extVersion, platform, version string) (extVersion, bool) {
	for _, v := range versions {
		if v.Version == version && v.platform() == platform && !v.preRelease() {
			return v, true
		}
	}
	return extVersion{}, false
}

// fileName mirrors the marketplace naming convention:
// publisher.extension-1.2.3.vsix, with @platform appended for
// platform-specific builds.
func fileName(id, ver, platform string) string {
	if platform == universal {
		return id + "-" + ver + ".vsix"
	}
	return id + "-" + ver + "@" + platform + ".vsix"
}

// downloadURLs returns the VSIX package URLs for a version entry, preferred
// source (CDN) first.
func downloadURLs(v extVersion) []string {
	var urls []string
	if v.AssetURI != "" {
		urls = append(urls, v.AssetURI+"/"+vsixAssetType)
	}
	if v.FallbackAssetURI != "" {
		u := v.FallbackAssetURI + "/" + vsixAssetType
		if v.TargetPlatform != "" {
			u += "?targetPlatform=" + url.QueryEscape(v.TargetPlatform)
		}
		urls = append(urls, u)
	}
	return urls
}

func queryExtension(c *http.Client, id string) (*extension, error) {
	body, err := json.Marshal(queryRequest{
		Filters: []queryFilter{{
			Criteria: []queryCriterion{
				{FilterType: filterInstallationTarget, Value: "Microsoft.VisualStudio.Code"},
				{FilterType: filterExtensionName, Value: id},
			},
			PageNumber: 1,
			PageSize:   1,
		}},
		Flags: flagIncludeVersions | flagIncludeVersionProperties | flagIncludeAssetURI,
	})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequest(http.MethodPost, queryURL, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", apiAccept)
	req.Header.Set("User-Agent", "vsixget/"+version)
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("marketplace query failed: %s", resp.Status)
	}
	var qr queryResponse
	// Cap the decode so a hostile or broken endpoint cannot OOM the process;
	// legitimate single-extension responses are at most a few MB.
	if err := json.NewDecoder(io.LimitReader(resp.Body, 32<<20)).Decode(&qr); err != nil {
		return nil, fmt.Errorf("decoding marketplace response: %w", err)
	}
	if len(qr.Results) == 0 || len(qr.Results[0].Extensions) == 0 {
		return nil, errors.New("not found on the marketplace")
	}
	ext := qr.Results[0].Extensions[0]
	if len(ext.Versions) == 0 {
		return nil, errors.New("has no published versions")
	}
	return &ext, nil
}

// download fetches the first URL that works into dest, writing through a
// temporary file so an interrupted run never leaves a partial .vsix behind.
func download(c *http.Client, urls []string, dest string) (int64, error) {
	if len(urls) == 0 {
		return 0, errors.New("marketplace response contained no download URLs")
	}
	tmp := dest + ".part"
	var lastErr error
	for _, u := range urls {
		n, err := fetch(c, u, tmp)
		if err == nil {
			if rerr := os.Rename(tmp, dest); rerr != nil {
				os.Remove(tmp)
				return 0, rerr
			}
			return n, nil
		}
		lastErr = err
	}
	os.Remove(tmp)
	return 0, lastErr
}

// httpsOnlyRedirect enforces the HTTPS-only rule on every redirect hop, not
// just the initial URL — Go's default policy would happily follow an
// https-to-http downgrade redirect. Setting CheckRedirect also disables the
// default 10-hop limit, so it is restored here.
func httpsOnlyRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	if req.URL.Scheme != "https" {
		return fmt.Errorf("refusing redirect to non-HTTPS URL %q", req.URL)
	}
	return nil
}

func newHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout, CheckRedirect: httpsOnlyRedirect}
}

func fetch(c *http.Client, rawURL, dest string) (int64, error) {
	// Asset URLs come from the (untrusted) marketplace response; never follow
	// them onto plain http or a non-HTTP scheme.
	if u, err := url.Parse(rawURL); err != nil {
		return 0, err
	} else if u.Scheme != "https" {
		return 0, fmt.Errorf("refusing non-HTTPS download URL %q", rawURL)
	}
	req, err := http.NewRequest(http.MethodGet, rawURL, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("User-Agent", "vsixget/"+version)
	resp, err := c.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("download failed: %s", resp.Status)
	}
	f, err := os.Create(dest)
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(f, resp.Body)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(dest)
		return 0, err
	}
	return n, nil
}

type stats struct {
	downloaded int
	present    int
	failed     int
}

// process downloads the extension's latest stable version for every requested
// target platform published at that version. Platforms without a build at
// that version — including ones the extension stopped publishing — are
// skipped; it is an error only when nothing matches at all.
func process(query, dl *http.Client, id string, platforms []string, outDir string, st *stats) error {
	ext, err := queryExtension(query, id)
	if err != nil {
		return err
	}
	canonical := ext.Publisher.PublisherName + "." + ext.ExtensionName
	// The response is untrusted input; its fields end up in filesystem paths.
	if !validID(canonical) {
		return fmt.Errorf("marketplace returned a suspicious extension identity %q", canonical)
	}
	latest, ok := latestStable(ext.Versions)
	if !ok {
		return errors.New("has only pre-release versions")
	}
	matched := 0
	for _, p := range platforms {
		v, ok := pickVersion(ext.Versions, p, latest)
		if !ok {
			continue
		}
		matched++
		name := fileName(canonical, v.Version, p)
		if strings.ContainsAny(name, `/\`) {
			return fmt.Errorf("refusing suspicious file name %q built from marketplace metadata", name)
		}
		dest := filepath.Join(outDir, name)
		if _, err := os.Stat(dest); err == nil {
			fmt.Printf("%-40s %-10s %s (already present)\n", canonical, p, v.Version)
			st.present++
			continue
		}
		n, err := download(dl, downloadURLs(v), dest)
		if err != nil {
			return fmt.Errorf("%s %s: %w", p, v.Version, err)
		}
		fmt.Printf("%-40s %-10s %s (%s)\n", canonical, p, v.Version, sizeStr(n))
		st.downloaded++
	}
	if matched == 0 {
		return fmt.Errorf("latest stable version %s is not published for any of: %s", latest, strings.Join(platforms, ", "))
	}
	return nil
}

func sizeStr(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
}

func usage() {
	fmt.Fprintf(flag.CommandLine.Output(), `vsixget %s - download VSIX packages from the Visual Studio Code Marketplace.

Usage:
  vsixget [flags] [extensions-file]

The extensions file (default "extensions.txt") lists one extension ID
(publisher.extension) per line. Blank lines and # comments are ignored.
For each extension, its latest stable version is downloaded for every
requested target platform it is published for at that version.

Flags:
`, version)
	flag.PrintDefaults()
}

func main() {
	outDir := flag.String("o", ".", "directory to download .vsix files into")
	platformsFlag := flag.String("platforms", strings.Join(defaultPlatforms, ","),
		"comma-separated target platforms to download when published\n(\"universal\" is the platform-independent build; unknown names are rejected)")
	showVersion := flag.Bool("version", false, "print version and exit")
	flag.Usage = usage
	flag.Parse()

	if *showVersion {
		fmt.Println("vsixget " + version)
		return
	}

	listFile := "extensions.txt"
	switch flag.NArg() {
	case 0:
	case 1:
		listFile = flag.Arg(0)
	default:
		usage()
		os.Exit(2)
	}

	platforms, err := parsePlatforms(*platformsFlag)
	if err != nil {
		fatal(err)
	}

	f, err := os.Open(listFile)
	if err != nil {
		fatal(err)
	}
	ids, err := parseList(f, listFile)
	f.Close()
	if err != nil {
		fatal(err)
	}
	if len(ids) == 0 {
		fatal(fmt.Errorf("%s contains no extension IDs", listFile))
	}

	if err := os.MkdirAll(*outDir, 0o755); err != nil {
		fatal(err)
	}
	// Sweep temp files stranded by interrupted or killed earlier runs; once
	// the extension moves on to a newer version, no download would ever
	// reference the stale name again.
	if entries, err := os.ReadDir(*outDir); err == nil {
		for _, e := range entries {
			if strings.HasSuffix(e.Name(), ".vsix.part") {
				os.Remove(filepath.Join(*outDir, e.Name()))
			}
		}
	}

	// The timeouts span reading the full response body; version histories can
	// be several MB and .vsix files tens of MB, so leave slow links room
	// without hanging forever.
	queryClient := newHTTPClient(2 * time.Minute)
	dlClient := newHTTPClient(15 * time.Minute)

	var st stats
	for _, id := range ids {
		if err := process(queryClient, dlClient, id, platforms, *outDir, &st); err != nil {
			fmt.Fprintf(os.Stderr, "error: %s: %v\n", id, err)
			st.failed++
		}
	}

	fmt.Printf("\n%d extension(s): %d file(s) downloaded, %d already present, %d failed\n",
		len(ids), st.downloaded, st.present, st.failed)
	if st.failed > 0 {
		os.Exit(1)
	}
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "error:", err)
	os.Exit(1)
}
