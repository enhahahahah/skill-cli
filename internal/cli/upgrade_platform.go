package cli

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"

	"github.com/wolvever/skill-cli/internal/capability"
	"github.com/wolvever/skill-cli/internal/hostutil"
)

// updateURLEnv names the environment variable that replaces the release
// manifest address, for a platform whose catalog gateway does not serve it.
const updateURLEnv = "SKILL_CLI_UPDATE_URL"

// platformManifestURL is the address of the platform release manifest that
// upgrade reads when neither updateURLEnv nor catalogURLEnv is set: the latest
// skill-cli version and the archive that carries it, served by the production
// gateway.
var platformManifestURL = "https://skill.miaoda.cn/api/v1/skill-cli/latest"

// platformManifestPath is the path of the release manifest on a gateway.
const platformManifestPath = "/api/v1/skill-cli/latest"

// upgradeManifestURL is the manifest address upgrade reads: updateURLEnv as
// given; otherwise, for a platform that sets catalogURLEnv and serves the
// manifest on the same gateway, the origin of catalogURLEnv with
// platformManifestPath; otherwise platformManifestURL. Blank values count as
// unset. The catalog token is not sent to the manifest, and the archive host is
// the same whichever address is used.
func upgradeManifestURL() (string, error) {
	if raw := strings.TrimSpace(os.Getenv(updateURLEnv)); raw != "" {
		if platformURL(raw) != nil {
			return "", capability.InvalidArgument(updateURLEnv + " must be an HTTP(S) URL without credentials or fragment")
		}

		return raw, nil
	}

	raw := strings.TrimSpace(os.Getenv(catalogURLEnv))
	if raw == "" {
		return platformManifestURL, nil
	}

	origin, err := hostutil.SourceOrigin(raw)
	if err != nil {
		return "", capability.InvalidArgument(catalogURLEnv + " must be an HTTP(S) address")
	}

	return origin + platformManifestPath, nil
}

const (
	maxReleaseManifest = 1 << 20
	maxReleaseArchive  = 256 << 20
	maxReleaseExpanded = 1 << 30
	maxReleaseChecksum = 1 << 20
)

// platformRelease is the document the platform endpoint serves: the latest
// version and the address of the archive that contains it.
type platformRelease struct {
	Version string `json:"version"`
	URL     string `json:"url"`
	Size    int64  `json:"size,omitempty"`
}

// platformURL accepts the HTTP(S) addresses of the platform endpoint and of
// the archive it names. Credentials, fragments and other schemes are rejected.
func platformURL(raw string) error {
	u, e := url.Parse(raw)
	if e != nil || u.Host == "" || u.User != nil || u.Fragment != "" || u.Opaque != "" || (u.Scheme != "http" && u.Scheme != "https") {
		return errors.New("update address must be an HTTP(S) URL without credentials or fragment")
	}
	return nil
}

// releaseDownloadHost is the only host upgrade downloads a release archive
// from. The manifest names the address; this check keeps it on the release host
// even when a redirect or a wrong manifest points somewhere else.
var releaseDownloadHost = "skill-cli.bj.bcebos.com"

// releaseDownloadURL accepts an archive address on releaseDownloadHost over
// HTTPS.
func releaseDownloadURL(raw string) error {
	u, e := url.Parse(raw)

	if e != nil || u.Host == "" || u.User != nil || u.Fragment != "" || u.Opaque != "" {
		return errors.New("release archive address must be an HTTPS URL on " + releaseDownloadHost + " without credentials or fragment")
	}

	if !strings.EqualFold(u.Hostname(), releaseDownloadHost) || u.Scheme != "https" {
		return errors.New("release archive must be downloaded from " + releaseDownloadHost + " over HTTPS")
	}

	return nil
}

func getFromPlatform(ctx context.Context, client *http.Client, raw string, limit int64) ([]byte, error) {
	if e := platformURL(raw); e != nil {
		return nil, capability.InvalidArgument(e.Error())
	}
	if client == nil {
		client = &http.Client{}
	}
	req, _ := http.NewRequestWithContext(ctx, "GET", raw, nil)
	resp, e := client.Do(req)
	if e != nil {
		return nil, errors.New("update download failed; check proxy and network")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, capability.NewFault("UPDATE_UNAVAILABLE", fmt.Sprintf("update endpoint returned HTTP %d", resp.StatusCode), "The platform needs to publish a skill-cli release before upgrading.", nil)
	}
	b, e := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if e != nil || int64(len(b)) > limit {
		return nil, errors.New("invalid or oversized update response")
	}
	return b, nil
}

// runPlatformUpgrade upgrades from the platform manifest at endpoint. The
// endpoint serves only its latest version, so a selected version is refused.
func runPlatformUpgrade(ctx context.Context, u *updater, endpoint string, selected string, check bool) (map[string]any, error) {
	if selected != "" {
		return nil, capability.InvalidArgument("the platform update endpoint only serves its latest version; omit the version argument")
	}
	if u.method != "" && u.method != "standalone" && !check {
		info := map[string]any{"current": u.current, "installed": false, "installation_method": u.method, "executable": u.target, "source": "platform", "status": "managed_install", "hint": managedUpgradeHint(u.method)}
		return info, capability.NewFault("UPDATE_MANAGED_INSTALL", "this executable is managed by "+u.method, managedUpgradeHint(u.method), nil)
	}
	if e := platformURL(endpoint); e != nil {
		return nil, capability.InvalidArgument(e.Error())
	}
	// Every address, the endpoint and each redirect, follows the platform rules
	// instead of the GitHub host list of the release updater.
	client := &http.Client{}
	if u.client != nil {
		*client = *u.client
	}
	client.CheckRedirect = func(r *http.Request, via []*http.Request) error {
		if len(via) > 5 {
			return errors.New("too many update redirects")
		}
		return platformURL(r.URL.String())
	}
	raw, e := getFromPlatform(ctx, client, endpoint, maxReleaseManifest)
	if e != nil {
		return nil, e
	}
	var release platformRelease
	if json.Unmarshal(raw, &release) != nil || !releaseTag.MatchString(release.Version) || platformURL(release.URL) != nil {
		return nil, capability.NewFault("UPDATE_UNAVAILABLE", "update endpoint returned an invalid release", "The platform needs to publish a version and archive address before upgrading.", nil)
	}
	if e := releaseDownloadURL(release.URL); e != nil {
		return nil, capability.NewFault("UPDATE_UNAVAILABLE", e.Error(), "The platform needs to publish the archive on the release host before upgrading.", nil)
	}

	currentCore := strings.SplitN(strings.SplitN(u.current, "+", 2)[0], "-", 2)[0]
	if !releaseTag.MatchString(currentCore) {
		return nil, capability.NewFault("UPDATE_VERSION_UNKNOWN", "cannot compare the installed version", "Use a versioned release or rebuild with the documented Version build flag.", nil)
	}
	method := u.method
	if method == "" {
		method = "standalone"
	}
	info := map[string]any{"current": u.current, "latest": release.Version, "available": newer(release.Version, u.current), "installed": false, "installation_method": method, "executable": u.target, "platform": u.goos + "/" + u.arch, "channel": "stable", "source": "platform"}
	if !newer(release.Version, u.current) {
		info["status"] = "up_to_date"
		return info, nil
	}
	info["status"] = "update_available"
	if method != "standalone" {
		info["status"] = "managed_install"
		info["hint"] = managedUpgradeHint(method)
		if check {
			return info, nil
		}
		return info, capability.NewFault("UPDATE_MANAGED_INSTALL", "this executable is managed by "+method, managedUpgradeHint(method), nil)
	}
	asset := platformAsset(u.goos, u.arch)
	if check {
		info["asset"] = asset
		return info, nil
	}
	// The archive request and each of its redirects stay on the release host.
	client.CheckRedirect = func(r *http.Request, via []*http.Request) error {
		if len(via) > 5 {
			return errors.New("too many update redirects")
		}

		return releaseDownloadURL(r.URL.String())
	}

	archive, e := getFromPlatform(ctx, client, release.URL, maxReleaseArchive)
	if e != nil {
		return info, e
	}
	if release.Size > 0 && release.Size != int64(len(archive)) {
		return info, capability.NewFault("UPDATE_UNAVAILABLE", "release archive size does not match the published size", "The installed executable was not modified. Publish the archive again.", nil)
	}
	binary, e := extractReleaseBinary(archive, asset)
	if e != nil {
		return info, e
	}
	if u.validateBinary != nil {
		if e = u.validateBinary(binary, u.goos, u.arch); e != nil {
			return info, e
		}
	}
	originalDigest, e := executableDigest(u.target)
	if e != nil {
		return info, e
	}
	var verify func(string) error
	if u.probe != nil {
		verify = func(candidate string) error {
			if e := u.probe(ctx, candidate, release.Version); e != nil {
				return capability.NewFault("UPDATE_VERIFICATION_FAILED", "new executable does not report the published version "+release.Version, "Build the release with -X github.com/wolvever/skill-cli/internal/cli.Version="+release.Version+" so that skill-cli version reports the published version.", nil)
			}
			return nil
		}
	}
	backup, e := installBinaryChecked(u.target, binary, u.goos, originalDigest, verify)
	if e != nil {
		return info, e
	}
	info["asset"] = asset
	info["installed"] = true
	info["backup"] = backup
	info["restart_required"] = true
	info["status"] = "installed"
	return info, nil
}

// platformAsset is the archive member name of the executable for a platform.
func platformAsset(goos, arch string) string {
	name := "skill-cli_" + goos + "_" + arch
	if goos == "windows" {
		name += ".exe"
	}
	return name
}

// releaseArchiveFault reports an archive that cannot be used as published.
func releaseArchiveFault(message string) error {
	return capability.NewFault("UPDATE_UNAVAILABLE", message, "The installed executable was not modified. Publish the release archive again.", nil)
}

type limitedReader struct {
	r         io.Reader
	remaining int64
}

func (l *limitedReader) Read(p []byte) (int, error) {
	if l.remaining <= 0 {
		return 0, releaseArchiveFault("release archive is too large")
	}
	if int64(len(p)) > l.remaining {
		p = p[:l.remaining]
	}
	n, err := l.r.Read(p)
	l.remaining -= int64(n)
	return n, err
}

// extractReleaseBinary reads the executable for this platform out of a .tar.gz
// archive that may contain several platforms. Members are selected by their
// exact base name, so packaging metadata beside the executable is ignored.
//
// When the archive carries checksums.txt, the executable must match it. An
// archive without one relies on the version check in verifyReleaseVersion.
func extractReleaseBinary(archive []byte, asset string) ([]byte, error) {
	gz, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return nil, releaseArchiveFault("release archive is not a gzip archive")
	}
	defer gz.Close()
	tr := tar.NewReader(&limitedReader{r: gz, remaining: maxReleaseExpanded})
	var binary, checksums []byte
	for {
		header, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, releaseArchiveFault("release archive cannot be read")
		}
		if header.Typeflag != tar.TypeReg {
			continue
		}
		switch path.Base(header.Name) {
		case asset:
			if binary != nil {
				return nil, releaseArchiveFault("duplicate executable in release archive")
			}
			if binary, err = io.ReadAll(io.LimitReader(tr, maxReleaseExpanded+1)); err != nil || len(binary) > maxReleaseExpanded {
				return nil, releaseArchiveFault("release archive cannot be read")
			}
		case "checksums.txt":
			if checksums != nil {
				return nil, releaseArchiveFault("duplicate checksum list in release archive")
			}
			if checksums, err = io.ReadAll(io.LimitReader(tr, maxReleaseChecksum+1)); err != nil || len(checksums) > maxReleaseChecksum {
				return nil, releaseArchiveFault("invalid or oversized checksum list")
			}
		}
	}
	if binary == nil {
		return nil, capability.NewFault("UPDATE_UNAVAILABLE", "release archive is missing "+asset, "Publish an archive that contains the platform executable before upgrading.", nil)
	}
	if checksums != nil {
		expected := ""
		for _, line := range strings.Split(string(checksums), "\n") {
			fields := strings.Fields(line)
			if len(fields) == 2 && strings.TrimPrefix(fields[1], "*") == asset {
				if expected != "" {
					return nil, releaseArchiveFault("duplicate binary checksum")
				}
				expected = fields[0]
			}
		}
		if decoded, err := hex.DecodeString(expected); err != nil || len(decoded) != 32 {
			return nil, capability.NewFault("CHECKSUM_MISMATCH", "missing or invalid SHA-256 checksum", "The installed executable was not modified.", nil)
		}
		sum := sha256.Sum256(binary)
		if !strings.EqualFold(expected, hex.EncodeToString(sum[:])) {
			return nil, capability.NewFault("CHECKSUM_MISMATCH", "release binary checksum mismatch", "The installed executable was not modified.", nil)
		}
	}
	return binary, nil
}
