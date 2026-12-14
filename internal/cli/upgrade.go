package cli

import (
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
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/gofrs/flock"
	"github.com/spf13/cobra"
	"github.com/wolvever/skill-cli/internal/capability"
	"github.com/wolvever/skill-cli/internal/hostutil"
)

const releaseRepo = "wolvever/skill-cli"

var releaseTag = regexp.MustCompile(`^v?(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)

func versionInfo() map[string]string {
	info := map[string]string{"version": effectiveVersion(), "os": runtime.GOOS, "arch": runtime.GOARCH, "repository": releaseRepo}
	method := "unknown"
	if target, err := os.Executable(); err == nil {
		if resolved, err := filepath.EvalSymlinks(target); err == nil {
			version, sum := buildModuleIdentity()
			method = detectInstallMethod(resolved, version, sum, buildDistribution)
		}
	}
	info["installation_method"] = method
	if buildDistribution != "" {
		info["distribution"] = buildDistribution
	}
	return info
}

type release struct {
	Tag        string `json:"tag_name"`
	Draft      bool   `json:"draft"`
	Prerelease bool   `json:"prerelease"`
	Assets     []struct {
		Name string `json:"name"`
		URL  string `json:"browser_download_url"`
	} `json:"assets"`
}
type updater struct {
	client              *http.Client
	api                 string
	validateURL         func(string) error
	target              string
	goos, arch, current string
	method              string
	validateBinary      func([]byte, string, string) error
	probe               func(context.Context, string, string) error
}

func releaseURL(raw string) error {
	u, e := url.Parse(raw)
	if e != nil || u.Scheme != "https" || u.User != nil || u.Fragment != "" {
		return errors.New("unsafe release URL")
	}
	if u.Host == "api.github.com" || u.Host == "github.com" || u.Host == "release-assets.githubusercontent.com" || u.Host == "objects.githubusercontent.com" {
		return nil
	}
	return errors.New("unexpected release download host")
}
func newUpdater() (*updater, error) {
	target, e := os.Executable()
	if e != nil {
		return nil, e
	}
	target, e = filepath.EvalSymlinks(target)
	if e != nil {
		return nil, e
	}
	h := &http.Client{Timeout: 60 * time.Second, Transport: hostutil.Transport(), CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) > 5 {
			return errors.New("too many release redirects")
		}
		return releaseURL(r.URL.String())
	}}
	moduleVersion, moduleSum := buildModuleIdentity()
	return &updater{client: h, api: "https://api.github.com/repos/" + releaseRepo + "/releases", validateURL: releaseURL, target: target, goos: runtime.GOOS, arch: runtime.GOARCH, current: effectiveVersion(), method: detectInstallMethod(target, moduleVersion, moduleSum, buildDistribution), validateBinary: validateReleaseBinary, probe: probeReleaseBinary}, nil
}
func (u *updater) get(ctx context.Context, raw string, limit int64) ([]byte, error) {
	if e := u.validateURL(raw); e != nil {
		return nil, e
	}
	req, _ := http.NewRequestWithContext(ctx, "GET", raw, nil)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "skill-cli-updater")
	resp, e := u.client.Do(req)
	if e != nil {
		return nil, errors.New("release download failed; check proxy and network")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, capability.NewFault("UPDATE_UNAVAILABLE", fmt.Sprintf("release endpoint returned HTTP %d", resp.StatusCode), "The project needs a published stable Release for this platform; source builds can still be rebuilt with Go.", nil)
	}
	b, e := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if e != nil || int64(len(b)) > limit {
		return nil, errors.New("invalid or oversized release response")
	}
	return b, nil
}
func newer(candidate, current string) bool {
	c := strings.Split(strings.TrimPrefix(candidate, "v"), ".")
	base := strings.SplitN(strings.TrimPrefix(current, "v"), "+", 2)[0]
	old := strings.Split(strings.SplitN(base, "-", 2)[0], ".")
	if len(c) != 3 || len(old) != 3 {
		return false
	}
	for i := 0; i < 3; i++ {
		a, e := strconv.Atoi(c[i])
		b, f := strconv.Atoi(old[i])
		if e != nil || f != nil {
			return false
		}
		if a != b {
			return a > b
		}
	}
	return strings.Contains(base, "-")
}
func (u *updater) run(ctx context.Context, tag string, check bool) (map[string]any, error) {
	if u.method != "" && u.method != "standalone" && !check {
		info := map[string]any{"current": u.current, "installed": false, "installation_method": u.method, "executable": u.target, "source": "github", "status": "managed_install", "hint": managedUpgradeHint(u.method)}
		return info, capability.NewFault("UPDATE_MANAGED_INSTALL", "this executable is managed by "+u.method, managedUpgradeHint(u.method), nil)
	}
	endpoint := u.api + "/latest"
	if tag != "" {
		if !releaseTag.MatchString(tag) {
			return nil, capability.InvalidArgument("version must be a stable vMAJOR.MINOR.PATCH tag")
		}
		endpoint = u.api + "/tags/" + tag
	}
	b, e := u.get(ctx, endpoint, 1<<20)
	if e != nil {
		return nil, e
	}
	var r release
	if json.Unmarshal(b, &r) != nil || !releaseTag.MatchString(r.Tag) || r.Draft || r.Prerelease {
		return nil, errors.New("expected a stable published release")
	}
	if tag != "" && r.Tag != tag {
		return nil, errors.New("release tag mismatch")
	}
	currentCore := strings.SplitN(strings.SplitN(u.current, "+", 2)[0], "-", 2)[0]
	if !releaseTag.MatchString(currentCore) {
		return nil, capability.NewFault("UPDATE_VERSION_UNKNOWN", "cannot compare the installed version", "Use a versioned release or rebuild with the documented Version build flag.", nil)
	}
	method := u.method
	if method == "" {
		method = "standalone"
	}
	info := map[string]any{"current": u.current, "latest": r.Tag, "available": newer(r.Tag, u.current), "installed": false, "installation_method": method, "executable": u.target, "platform": u.goos + "/" + u.arch, "channel": "stable", "source": "github"}
	if !newer(r.Tag, u.current) {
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
	asset := "skill-cli_" + u.goos + "_" + u.arch
	if u.goos == "windows" {
		asset += ".exe"
	}
	urls := map[string]string{}
	for _, a := range r.Assets {
		if _, exists := urls[a.Name]; exists {
			return nil, errors.New("duplicate release asset")
		}
		urls[a.Name] = a.URL
	}
	if urls[asset] == "" || urls["checksums.txt"] == "" {
		return info, capability.NewFault("UPDATE_UNAVAILABLE", "release is missing the platform binary or checksums.txt", "Publish the matching platform asset and checksums.txt before upgrading.", nil)
	}
	// Metadata may not redirect the initial asset to a different repository.
	prefix := "https://github.com/" + releaseRepo + "/releases/download/" + r.Tag + "/"
	if strings.HasPrefix(u.api, "https://api.github.com/") && (urls[asset] != prefix+asset || urls["checksums.txt"] != prefix+"checksums.txt") {
		return nil, errors.New("release asset is outside the pinned repository/tag")
	}
	info["asset"] = asset
	if check {
		return info, nil
	}
	originalDigest, e := executableDigest(u.target)
	if e != nil {
		return info, e
	}
	sums, e := u.get(ctx, urls["checksums.txt"], 1<<20)
	if e != nil {
		return nil, e
	}
	expected := ""
	for _, line := range strings.Split(string(sums), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && strings.TrimPrefix(fields[1], "*") == asset {
			if expected != "" {
				return nil, errors.New("duplicate binary checksum")
			}
			expected = fields[0]
		}
	}
	if decoded, e := hex.DecodeString(expected); e != nil || len(decoded) != 32 {
		return nil, errors.New("missing or invalid SHA-256 checksum")
	}
	binary, e := u.get(ctx, urls[asset], 64<<20)
	if e != nil {
		return nil, e
	}
	sum := sha256.Sum256(binary)
	if !strings.EqualFold(expected, hex.EncodeToString(sum[:])) {
		return nil, capability.NewFault("CHECKSUM_MISMATCH", "release binary checksum mismatch", "The installed executable was not modified.", nil)
	}
	if u.validateBinary != nil {
		if e = u.validateBinary(binary, u.goos, u.arch); e != nil {
			return info, e
		}
	}
	var verify func(string) error
	if u.probe != nil {
		verify = func(path string) error { return u.probe(ctx, path, r.Tag) }
	}
	backup, e := installBinaryChecked(u.target, binary, u.goos, originalDigest, verify)
	if e != nil {
		return info, e
	}
	info["installed"] = true
	info["backup"] = backup
	info["restart_required"] = true
	info["status"] = "installed"
	return info, nil
}

func executableDigest(target string) (string, error) {
	f, err := os.Open(target)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func installBinary(target string, data []byte, goos string) (string, error) {
	return installBinaryChecked(target, data, goos, "", nil)
}

func installBinaryChecked(target string, data []byte, goos, expectedDigest string, verify func(string) error) (string, error) {
	lock := flock.New(target + ".update.lock")
	ok, e := lock.TryLock()
	if e != nil {
		return "", e
	}
	if !ok {
		return "", capability.NewFault("UPDATE_BUSY", "another upgrade is in progress", "Wait for the other update to finish, then run skill-cli version.", nil)
	}
	defer lock.Close()
	if expectedDigest != "" {
		actual, err := executableDigest(target)
		if err != nil {
			return "", err
		}
		if actual != expectedDigest {
			return "", capability.NewFault("UPDATE_CONFLICT", "executable changed while downloading the update", "Another process may have upgraded it. Run skill-cli version and check again.", nil)
		}
	}
	original, e := os.Stat(target)
	if e != nil {
		return "", e
	}
	if !original.Mode().IsRegular() {
		return "", errors.New("upgrade target must be a regular file")
	}
	pattern := ".skill-cli-update-*"
	if goos == "windows" {
		pattern += ".exe"
	}
	staged, e := os.CreateTemp(filepath.Dir(target), pattern)
	if e != nil {
		return "", e
	}
	name := staged.Name()
	defer os.Remove(name)
	if _, e = staged.Write(data); e == nil {
		e = staged.Chmod(original.Mode().Perm())
	}
	if e == nil {
		e = staged.Sync()
	}
	ce := staged.Close()
	if e == nil {
		e = ce
	}
	if e != nil {
		return "", e
	}
	if verify != nil {
		if e = verify(name); e != nil {
			return "", e
		}
	}
	backupPattern := "skill-cli-previous-*"
	if goos == "windows" {
		backupPattern += ".exe"
	}
	backup, e := os.CreateTemp(filepath.Dir(target), backupPattern)
	if e != nil {
		return "", e
	}
	old := backup.Name()
	_ = backup.Close()
	if goos == "windows" {
		_ = os.Remove(old)
		if e = os.Rename(target, old); e != nil {
			return "", errors.New("cannot move the running executable; close other instances or use a manual installation")
		}
	} else {
		// Copy the old inode before atomic publication: running Unix processes
		// continue using their executable, and rollback still has complete bytes.
		f, err := os.Open(target)
		if err != nil {
			_ = os.Remove(old)
			return "", err
		}
		b, err := os.OpenFile(old, os.O_WRONLY|os.O_TRUNC, original.Mode().Perm())
		if err != nil {
			f.Close()
			_ = os.Remove(old)
			return "", err
		}
		_, err = io.Copy(b, f)
		if err == nil {
			err = b.Chmod(original.Mode().Perm())
		}
		if err == nil {
			err = b.Sync()
		}
		f.Close()
		closeErr := b.Close()
		if err == nil {
			err = closeErr
		}
		if err != nil {
			_ = os.Remove(old)
			return "", err
		}
	}
	if e = os.Rename(name, target); e != nil {
		var rollback error
		if goos == "windows" {
			rollback = os.Rename(old, target)
		} else {
			_ = os.Remove(old)
		}
		if rollback != nil {
			return old, fmt.Errorf("upgrade failed; restore executable from %s", old)
		}
		return "", e
	}
	if verify != nil {
		if e = verify(target); e != nil {
			if goos == "windows" {
				if err := os.Rename(target, name); err != nil {
					return old, capability.NewFault("UPDATE_ROLLBACK_FAILED", "cannot retire the failed replacement", "Restore the previous executable from "+old, nil)
				}
			}
			if err := os.Rename(old, target); err != nil {
				return old, capability.NewFault("UPDATE_ROLLBACK_FAILED", "cannot restore the previous executable", "Restore the previous executable from "+old, nil)
			}
			return "", capability.NewFault("UPDATE_ROLLED_BACK", "new executable failed verification; previous version restored", "The upgrade was rolled back. Check the release binary before trying again.", nil)
		}
	}
	return old, nil
}
func upgradeCommand(o *options) *cobra.Command {
	var tag string
	var check bool
	cmd := &cobra.Command{Use: "upgrade [version]", Short: "Check/install a stable release with startup verification (the platform release manifest)", Args: cobra.MaximumNArgs(1), RunE: func(c *cobra.Command, args []string) error {
		selected, err := upgradeVersion(args, tag)
		if err != nil {
			return err
		}
		u, e := newUpdater()
		if e != nil {
			return e
		}
		defer u.client.CloseIdleConnections()
		ctx, cancel := context.WithTimeout(c.Context(), 2*time.Minute)
		defer cancel()
		endpoint, e := upgradeManifestURL()
		if e != nil {
			return printResult(c, o, nil, e)
		}
		result, e := runPlatformUpgrade(ctx, u, endpoint, selected, check)
		return printResult(c, o, result, e)
	}}
	cmd.Flags().BoolVar(&check, "check", false, "Only check release metadata; do not change the executable")
	cmd.Flags().StringVar(&tag, "version", "", "Select a stable release tag; older/equal versions are not installed")
	return cmd
}

func upgradeVersion(args []string, flag string) (string, error) {
	if len(args) > 0 && flag != "" {
		return "", capability.InvalidArgument("choose a positional version or --version, not both")
	}
	tag := flag
	if len(args) > 0 {
		tag = args[0]
	}
	if tag == "" || tag == "latest" {
		return "", nil
	}
	if !releaseTag.MatchString(tag) {
		return "", capability.InvalidArgument("version must be latest or a stable MAJOR.MINOR.PATCH version")
	}
	return "v" + strings.TrimPrefix(tag, "v"), nil
}
