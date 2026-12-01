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

var releaseTag = regexp.MustCompile(`^v?[0-9]+\.[0-9]+\.[0-9]+$`)

func versionInfo() map[string]string {
	return map[string]string{"version": Version, "os": runtime.GOOS, "arch": runtime.GOARCH, "repository": releaseRepo}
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
	return &updater{h, "https://api.github.com/repos/" + releaseRepo + "/releases", releaseURL, target, runtime.GOOS, runtime.GOARCH, Version}, nil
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
	old := strings.Split(strings.SplitN(strings.TrimPrefix(current, "v"), "-", 2)[0], ".")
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
	return strings.Contains(current, "-")
}
func (u *updater) run(ctx context.Context, tag string, check bool) (map[string]any, error) {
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
	info := map[string]any{"current": u.current, "latest": r.Tag, "available": newer(r.Tag, u.current), "installed": false}
	if check || !newer(r.Tag, u.current) {
		return info, nil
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
		return nil, errors.New("release is missing the platform binary or checksums.txt")
	}
	// Metadata may not redirect the initial asset to a different repository.
	prefix := "https://github.com/" + releaseRepo + "/releases/download/" + r.Tag + "/"
	if strings.HasPrefix(u.api, "https://api.github.com/") && (urls[asset] != prefix+asset || urls["checksums.txt"] != prefix+"checksums.txt") {
		return nil, errors.New("release asset is outside the pinned repository/tag")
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
	backup, e := installBinary(u.target, binary, u.goos)
	if e != nil {
		return nil, e
	}
	info["installed"] = true
	info["backup"] = backup
	info["restart_required"] = true
	return info, nil
}
func installBinary(target string, data []byte, goos string) (string, error) {
	lock := flock.New(target + ".update.lock")
	ok, e := lock.TryLock()
	if e != nil {
		return "", e
	}
	if !ok {
		return "", errors.New("another upgrade is in progress")
	}
	defer lock.Close()
	original, e := os.Stat(target)
	if e != nil {
		return "", e
	}
	if !original.Mode().IsRegular() {
		return "", errors.New("upgrade target must be a regular file")
	}
	staged, e := os.CreateTemp(filepath.Dir(target), ".skill-cli-update-*")
	if e != nil {
		return "", e
	}
	name := staged.Name()
	defer os.Remove(name)
	if _, e = staged.Write(data); e == nil {
		e = staged.Chmod(original.Mode())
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
	if goos != "windows" {
		return "", os.Rename(name, target)
	}
	backup, e := os.CreateTemp(filepath.Dir(target), "skill-cli-previous-*.exe")
	if e != nil {
		return "", e
	}
	old := backup.Name()
	_ = backup.Close()
	_ = os.Remove(old)
	if e = os.Rename(target, old); e != nil {
		return "", errors.New("cannot move the running executable; close other instances or use a manual installation")
	}
	if e = os.Rename(name, target); e != nil {
		rollback := os.Rename(old, target)
		if rollback != nil {
			return old, fmt.Errorf("upgrade failed; restore executable from %s", old)
		}
		return "", e
	}
	return old, nil
}
func upgradeCommand(o *options) *cobra.Command {
	var tag string
	var check bool
	cmd := &cobra.Command{Use: "upgrade", Aliases: []string{"update"}, Short: "Check/install a stable GitHub Release after SHA-256 verification", Args: cobra.NoArgs, RunE: func(c *cobra.Command, _ []string) error {
		u, e := newUpdater()
		if e != nil {
			return e
		}
		defer u.client.CloseIdleConnections()
		ctx, cancel := context.WithTimeout(c.Context(), 2*time.Minute)
		defer cancel()
		result, e := u.run(ctx, tag, check)
		return printResult(c, o, result, e)
	}}
	cmd.Flags().BoolVar(&check, "check", false, "Only check release metadata; do not change the executable")
	cmd.Flags().StringVar(&tag, "version", "", "Select a stable release tag; older/equal versions are not installed")
	return cmd
}
