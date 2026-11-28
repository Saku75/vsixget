package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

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
// an error instead of a silently incomplete mirror; the config schema enforces
// the same list.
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

// property returns the value of a version property, or "" when absent.
func (v extVersion) property(key string) string {
	for _, p := range v.Properties {
		if p.Key == key {
			return p.Value
		}
	}
	return ""
}

func (v extVersion) preRelease() bool {
	return strings.EqualFold(v.property(preReleaseKey), "true")
}

func (v extVersion) platform() string {
	if v.TargetPlatform == "" || v.TargetPlatform == universal {
		return universal
	}
	return v.TargetPlatform
}

// anchorVersion resolves a configured version selector to a concrete version
// string. The marketplace lists versions newest first, which is the ordering
// contract VS Code's own gallery client relies on.
func anchorVersion(versions []extVersion, want string) (string, error) {
	switch want {
	case "", versionLatest:
		for _, v := range versions {
			if !v.preRelease() {
				return v.Version, nil
			}
		}
		return "", errors.New("has only pre-release versions")
	case versionPrerelease:
		if len(versions) == 0 {
			return "", errors.New("has no published versions")
		}
		return versions[0].Version, nil
	default:
		for _, v := range versions {
			if v.Version == want {
				return want, nil
			}
		}
		return "", fmt.Errorf("version %s is not published", want)
	}
}

// pick returns the entry for the given target platform at exactly the given
// version. Anchoring on one version (rather than taking each platform's newest
// entry independently) prevents downloading obsolete builds for platforms an
// extension stopped publishing — e.g. the years-old universal packages of
// extensions that later went platform-specific. This matches VS Code, which
// derives an extension's target platforms from its resolved version only.
func pick(versions []extVersion, platform, version string) (extVersion, bool) {
	for _, v := range versions {
		if v.Version == version && v.platform() == platform {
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

// queryExtension looks an extension up on the marketplace, retrying transient
// failures.
func queryExtension(ctx context.Context, c *http.Client, id string, onRetry retryFunc) (*extension, error) {
	return withRetry(ctx, onRetry, func() (*extension, error) {
		return queryOnce(ctx, c, id)
	})
}

func queryOnce(ctx context.Context, c *http.Client, id string) (*extension, error) {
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
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, queryURL, bytes.NewReader(body))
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
		return nil, newStatusError("marketplace query", resp)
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
