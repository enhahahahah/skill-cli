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
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/wolvever/skill-cli/internal/capability"
)

type archiveMember struct {
	data  []byte
	link  string
	apple bool
}

// platformArchive builds the .tar.gz a platform publishes: one top-level
// directory, the executables for several platforms and a checksum list.
func platformArchive(t *testing.T, members map[string]archiveMember, withChecksums bool, checksums string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, name := range []string{"skill-cli-main-abc1234/", "skill-cli-main-abc1234/bin/"} {
		if err := tw.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeDir, Mode: 0o755}); err != nil {
			t.Fatal(err)
		}
	}
	for name, member := range members {
		full := "skill-cli-main-abc1234/bin/" + name
		if member.apple {
			full = "skill-cli-main-abc1234/bin/._" + name
		}
		header := &tar.Header{Name: full, Typeflag: tar.TypeReg, Mode: 0o755, Size: int64(len(member.data))}
		if member.link != "" {
			header.Typeflag, header.Linkname, header.Size = tar.TypeSymlink, member.link, 0
		}
		if err := tw.WriteHeader(header); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(member.data); err != nil {
			t.Fatal(err)
		}
	}
	if withChecksums {
		data := []byte(checksums)
		if err := tw.WriteHeader(&tar.Header{Name: "skill-cli-main-abc1234/bin/checksums.txt", Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(data))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func checksumLine(data []byte, asset string) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]) + "  " + asset + "\n"
}

// platformEndpoint serves a release document and its archive.
type platformEndpoint struct {
	release string
	archive http.Handler
	hits    map[string]int
	srv     *httptest.Server
}

func newPlatformEndpoint(t *testing.T, release string, archive []byte) *platformEndpoint {
	t.Helper()
	e := &platformEndpoint{release: release, hits: map[string]int{}}
	e.archive = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(archive) })
	// Release archives are downloaded over HTTPS only, so the test server speaks TLS.
	e.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.hits[r.URL.Path]++
		switch r.URL.Path {
		case "/api/v1/skill-cli/latest":
			_, _ = w.Write([]byte(e.release))
		case "/releases/latest/skill-cli.tar.gz":
			e.archive.ServeHTTP(w, r)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	// The simulated object storage is the release host of this test.
	host, _ := url.Parse(e.srv.URL)

	previous := releaseDownloadHost
	releaseDownloadHost = host.Hostname()
	t.Cleanup(func() { releaseDownloadHost = previous })

	t.Cleanup(e.srv.Close)

	return e
}

func platformReleaseDocument(e *platformEndpoint, version string, size int64) string {
	doc := map[string]any{"version": version, "url": e.srv.URL + "/releases/latest/skill-cli.tar.gz"}
	if size > 0 {
		doc["size"] = size
	}
	raw, _ := json.Marshal(doc)
	return string(raw)
}

func newPlatformUpdater(e *platformEndpoint, target string) *updater {
	return &updater{client: e.srv.Client(), api: "https://api.github.com/releases", target: target, goos: "linux", arch: "amd64", current: "0.1.0-dev", validateBinary: func([]byte, string, string) error { return nil }, probe: func(context.Context, string, string) error { return nil }}
}

func platformTarget(t *testing.T) string {
	t.Helper()
	target := filepath.Join(t.TempDir(), "skill-cli")
	// Windows starts an executable by its .exe name, as a real skill-cli.exe install has.
	if runtime.GOOS == "windows" {
		target += ".exe"
	}
	if err := os.WriteFile(target, []byte("original"), 0o755); err != nil {
		t.Fatal(err)
	}
	return target
}

func TestPlatformUpgradeChecksThenInstalls(t *testing.T) {
	binary := []byte("new platform executable")
	archive := platformArchive(t, map[string]archiveMember{
		"skill-cli_linux_amd64":        {data: binary},
		"skill-cli_linux_amd64.exe":    {data: []byte("decoy")},
		"skill-cli_darwin_arm64":       {data: []byte("other platform")},
		"skill-cli_linux_amd64.apple":  {apple: true, data: []byte("packaging metadata")},
		"skill-cli_linux_amd64.sha256": {data: []byte("not the executable")},
	}, true, checksumLine(binary, "skill-cli_linux_amd64"))
	e := newPlatformEndpoint(t, "", archive)
	e.release = platformReleaseDocument(e, "v0.4.0", int64(len(archive)))
	target := platformTarget(t)
	u := newPlatformUpdater(e, target)

	// --check reads the release document only and leaves the executable alone.
	info, err := runPlatformUpgrade(context.Background(), u, e.srv.URL+"/api/v1/skill-cli/latest", "", true)
	if err != nil || info["status"] != "update_available" || info["installed"] != false || info["source"] != "platform" || info["asset"] != "skill-cli_linux_amd64" {
		t.Fatal(info, err)
	}
	if e.hits["/releases/latest/skill-cli.tar.gz"] != 0 {
		t.Fatal("check downloaded the archive")
	}

	info, err = runPlatformUpgrade(context.Background(), u, e.srv.URL+"/api/v1/skill-cli/latest", "", false)
	if err != nil || info["installed"] != true || info["status"] != "installed" || info["restart_required"] != true {
		t.Fatal(info, err)
	}
	if got, _ := os.ReadFile(target); string(got) != string(binary) {
		t.Fatal("not installed")
	}
	if backup, err := os.ReadFile(info["backup"].(string)); err != nil || string(backup) != "original" {
		t.Fatal("backup not preserved", err)
	}

	// The installed version reports the published one: nothing newer is offered.
	u.current = "v0.4.0"
	info, err = runPlatformUpgrade(context.Background(), u, e.srv.URL+"/api/v1/skill-cli/latest", "", false)
	if err != nil || info["status"] != "up_to_date" || info["available"] != false {
		t.Fatal(info, err)
	}
}

func TestPlatformUpgradeRefusals(t *testing.T) {
	archive := platformArchive(t, map[string]archiveMember{"skill-cli_linux_amd64": {data: []byte("new")}}, true, "")
	endpoint := "/api/v1/skill-cli/latest"
	for _, tc := range []struct {
		name     string
		endpoint string
		selected string
		release  string
		code     string
	}{
		{name: "selected version", endpoint: endpoint, selected: "v0.4.0", code: "INVALID_ARGUMENT"},
		{name: "endpoint with credentials", endpoint: "https://user:pass@gateway.example/latest", code: "INVALID_ARGUMENT"},
		{name: "endpoint with another scheme", endpoint: "ftp://gateway.example/latest", code: "INVALID_ARGUMENT"},
		{name: "release without version", endpoint: endpoint, release: `{"url":"https://store.example/a.tar.gz"}`, code: "UPDATE_UNAVAILABLE"},
		{name: "release with unstable version", endpoint: endpoint, release: `{"version":"0.1.0-dev","url":"https://store.example/a.tar.gz"}`, code: "UPDATE_UNAVAILABLE"},
		{name: "release without archive address", endpoint: endpoint, release: `{"version":"v0.4.0"}`, code: "UPDATE_UNAVAILABLE"},
		{name: "release is not JSON", endpoint: endpoint, release: `<html>latest</html>`, code: "UPDATE_UNAVAILABLE"},
	} {
		e := newPlatformEndpoint(t, tc.release, archive)
		if tc.release == "" {
			e.release = platformReleaseDocument(e, "v0.4.0", 0)
		}
		target := platformTarget(t)
		address := tc.endpoint
		if !strings.Contains(address, "://") {
			address = e.srv.URL + address
		}
		_, err := runPlatformUpgrade(context.Background(), newPlatformUpdater(e, target), address, tc.selected, false)
		code, _ := capability.ErrorDetails(err)
		if err == nil || code != tc.code {
			t.Fatalf("%s: code=%q err=%v", tc.name, code, err)
		}
		if got, _ := os.ReadFile(target); string(got) != "original" {
			t.Fatalf("%s: executable was modified", tc.name)
		}
	}

	// The endpoint is unreachable or fails: nothing is installed.
	e := newPlatformEndpoint(t, "", archive)
	closed := e.srv.URL
	e.srv.Close()
	target := platformTarget(t)
	if _, err := runPlatformUpgrade(context.Background(), newPlatformUpdater(e, target), closed+endpoint, "", false); err == nil {
		t.Fatal("unreachable endpoint accepted")
	}
	if got, _ := os.ReadFile(target); string(got) != "original" {
		t.Fatal("executable was modified")
	}

	// An executable owned by a package manager is reported, never replaced.
	e = newPlatformEndpoint(t, "", archive)
	e.release = platformReleaseDocument(e, "v0.4.0", 0)
	target = platformTarget(t)
	u := newPlatformUpdater(e, target)
	u.method = "homebrew"
	info, err := runPlatformUpgrade(context.Background(), u, e.srv.URL+endpoint, "", false)
	if code, _ := capability.ErrorDetails(err); code != "UPDATE_MANAGED_INSTALL" || info["status"] != "managed_install" {
		t.Fatal(info, err)
	}
	if got, _ := os.ReadFile(target); string(got) != "original" {
		t.Fatal("managed executable was modified")
	}
	info, err = runPlatformUpgrade(context.Background(), u, e.srv.URL+endpoint, "", true)
	if err != nil || info["status"] != "managed_install" || info["installed"] != false {
		t.Fatal(info, err)
	}
}

func TestPlatformUpgradeArchiveProblems(t *testing.T) {
	binary := []byte("new platform executable")
	asset := "skill-cli_linux_amd64"
	for _, tc := range []struct {
		name       string
		archive    []byte
		size       int64
		probeError error
		code       string
	}{
		{name: "archive size differs from the published size", archive: platformArchive(t, map[string]archiveMember{asset: {data: binary}}, true, ""), size: 1 << 20, code: "UPDATE_UNAVAILABLE"},
		{name: "archive is not gzip", archive: []byte("not an archive"), code: "UPDATE_UNAVAILABLE"},
		{name: "archive lacks the platform executable", archive: platformArchive(t, map[string]archiveMember{"skill-cli_darwin_arm64": {data: binary}}, true, ""), code: "UPDATE_UNAVAILABLE"},
		{name: "executable does not match checksums.txt", archive: platformArchive(t, map[string]archiveMember{asset: {data: binary}}, true, checksumLine([]byte("another build"), asset)), code: "CHECKSUM_MISMATCH"},
		{name: "checksums.txt lacks the executable", archive: platformArchive(t, map[string]archiveMember{asset: {data: binary}}, true, checksumLine(binary, "skill-cli_linux_arm64")), code: "CHECKSUM_MISMATCH"},
		{name: "candidate does not report the published version", archive: platformArchive(t, map[string]archiveMember{asset: {data: binary}}, true, checksumLine(binary, asset)), probeError: errors.New("version mismatch"), code: "UPDATE_VERIFICATION_FAILED"},
	} {
		e := newPlatformEndpoint(t, "", tc.archive)
		e.release = platformReleaseDocument(e, "v0.4.0", tc.size)
		target := platformTarget(t)
		u := newPlatformUpdater(e, target)
		if tc.probeError != nil {
			u.probe = func(context.Context, string, string) error { return tc.probeError }
		}
		_, err := runPlatformUpgrade(context.Background(), u, e.srv.URL+"/api/v1/skill-cli/latest", "", false)
		code, _ := capability.ErrorDetails(err)
		if err == nil || code != tc.code {
			t.Fatalf("%s: code=%q err=%v", tc.name, code, err)
		}
		if got, _ := os.ReadFile(target); string(got) != "original" {
			t.Fatalf("%s: executable was modified", tc.name)
		}
	}
}

// The manifest is read from the platform, but the archive itself is only
// downloaded from the release host over HTTPS.
func TestPlatformUpgradeRefusesOtherDownloadHosts(t *testing.T) {
	// The published archive address is accepted; the same host over plain HTTP is not.
	if err := releaseDownloadURL("https://skill-cli.bj.bcebos.com/latest/skill-cli.tar.gz"); err != nil {
		t.Fatal(err)
	}

	if err := releaseDownloadURL("http://skill-cli.bj.bcebos.com/latest/skill-cli.tar.gz"); err == nil {
		t.Fatal("plain HTTP release address accepted")
	}

	for _, tc := range []struct{ host, address, contains string }{
		{"downloads.example.com", "https://downloads.example.com/a.tar.gz", ""},
		{"downloads.example.com", "https://evil.example/a.tar.gz", "release archive must be downloaded from downloads.example.com"},
		{"downloads.example.com", "http://downloads.example.com/a.tar.gz", "release archive must be downloaded from downloads.example.com"},
		{"downloads.example.com", "https://user:pass@downloads.example.com/a.tar.gz", "update endpoint returned an invalid release"},
	} {
		archive := platformArchive(t, map[string]archiveMember{"skill-cli_linux_amd64": {data: []byte("new")}}, true, "")
		e := newPlatformEndpoint(t, "", archive)

		releaseDownloadHost = tc.host

		e.release = `{"version":"v0.4.0","url":"` + tc.address + `"}`

		target := platformTarget(t)
		u := newPlatformUpdater(e, target)
		host := e.srv.URL[len("https://"):]
		u.client = &http.Client{Transport: localOnlyTransport{host: host, base: e.srv.Client().Transport}}
		_, err := runPlatformUpgrade(context.Background(), u, e.srv.URL+"/api/v1/skill-cli/latest", "", false)

		if tc.contains == "" {
			// The address is accepted; the request is then stopped before it leaves this process.
			if err == nil || strings.Contains(err.Error(), "release archive") {
				t.Fatalf("%s: address was not accepted: %v", tc.address, err)
			}

			continue
		}

		if err == nil || !strings.Contains(err.Error(), tc.contains) {
			t.Fatalf("%s: got %v", tc.address, err)
		}
	}
}

// localOnlyTransport carries requests to the local test server only; an
// archive download from anywhere else is stopped before it leaves the process.
type localOnlyTransport struct {
	host string
	base http.RoundTripper
}

func (l localOnlyTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Host != l.host {
		return nil, errors.New("request must not leave this test")
	}

	return l.base.RoundTrip(req)
}

// A platform may publish a version without a checksum list; the version the
// candidate reports is then the only check beyond its file format.
func TestPlatformUpgradeWithoutChecksumList(t *testing.T) {
	binary := []byte("new platform executable")
	e := newPlatformEndpoint(t, "", platformArchive(t, map[string]archiveMember{"skill-cli_linux_amd64": {data: binary}}, false, ""))
	e.release = platformReleaseDocument(e, "v0.4.0", 0)
	target := platformTarget(t)
	var probed string
	u := newPlatformUpdater(e, target)
	u.probe = func(_ context.Context, path, version string) error {
		probed = version
		return nil
	}
	info, err := runPlatformUpgrade(context.Background(), u, e.srv.URL+"/api/v1/skill-cli/latest", "", false)
	if err != nil || info["installed"] != true {
		t.Fatal(info, err)
	}
	if got, _ := os.ReadFile(target); string(got) != string(binary) || probed != "v0.4.0" {
		t.Fatal("not installed", probed)
	}
}

func TestExtractReleaseBinaryIgnoresLinksAndMetadata(t *testing.T) {
	binary := []byte("new platform executable")
	asset := "skill-cli_linux_amd64"
	archive := platformArchive(t, map[string]archiveMember{
		asset:                       {data: binary},
		"._" + asset:                {apple: true, data: []byte("AppleDouble")},
		"skill-cli_linux_amd64.txt": {data: []byte("same prefix")},
	}, true, checksumLine(binary, asset))
	got, err := extractReleaseBinary(archive, asset)
	if err != nil || !bytes.Equal(got, binary) {
		t.Fatal("wrong member selected", err)
	}

	// A link named like the executable is not a regular file and is not followed.
	link := platformArchive(t, map[string]archiveMember{asset: {link: "/etc/passwd"}}, false, "")
	if _, err := extractReleaseBinary(link, asset); err == nil {
		t.Fatal("link accepted as executable")
	}

	// Two executables for the same platform leave the choice ambiguous.
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, dir := range []string{"first/", "second/"} {
		name := dir + asset
		if err := tw.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Size: int64(len(binary))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(binary); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := extractReleaseBinary(buf.Bytes(), asset); err == nil {
		t.Fatal("duplicate executable accepted")
	}
}

// The upgrade command reads SKILL_CLI_UPDATE_URL when it is set; otherwise the
// origin of SKILL_CLI_CATALOG_URL serves the manifest; otherwise the production
// manifest is read.
func TestPlatformUpgradeManifestAddressPriority(t *testing.T) {
	const production = "https://skill.miaoda.cn/api/v1/skill-cli/latest"
	if platformManifestURL != production {
		t.Fatal("platform manifest address changed", platformManifestURL)
	}

	t.Setenv(updateURLEnv, "")

	for _, tc := range []struct{ catalog, want string }{
		{"", production},
		{"  ", production},
		{"http://skill.miaoda-dev.baidu-int.com/api/v1/skill-configs", "http://skill.miaoda-dev.baidu-int.com/api/v1/skill-cli/latest"},
		{"HTTPS://Skill.Example:443/api/v1/skills/", "https://skill.example/api/v1/skill-cli/latest"},
		{"http://127.0.0.1:8080/prefix/api/v1/skill-configs", "http://127.0.0.1:8080/api/v1/skill-cli/latest"},
	} {
		t.Setenv(catalogURLEnv, tc.catalog)
		if got, err := upgradeManifestURL(); err != nil || got != tc.want {
			t.Fatal(tc.catalog, got, err)
		}
	}

	for _, catalog := range []string{"ftp://gateway.example/api/v1/skills", "https://user@gateway.example/api", "https://gateway.example/api?x=1"} {
		t.Setenv(catalogURLEnv, catalog)
		if _, err := upgradeManifestURL(); err == nil || !strings.Contains(err.Error(), catalogURLEnv) {
			t.Fatal("invalid catalog address accepted", catalog, err)
		}
	}

	const dev = "http://skill.miaoda-dev.baidu-int.com/api/v1/skill-configs"
	for _, tc := range []struct{ update, catalog, want string }{
		{"https://mirror.example/prefix/latest?channel=test", "", "https://mirror.example/prefix/latest?channel=test"},
		{" http://127.0.0.1:8080/api/v1/skill-cli/latest ", dev, "http://127.0.0.1:8080/api/v1/skill-cli/latest"},
		{"https://mirror.example/latest", "ftp://catalog.example/api", "https://mirror.example/latest"},
		{"  ", dev, "http://skill.miaoda-dev.baidu-int.com/api/v1/skill-cli/latest"},
	} {
		t.Setenv(updateURLEnv, tc.update)
		t.Setenv(catalogURLEnv, tc.catalog)
		if got, err := upgradeManifestURL(); err != nil || got != tc.want {
			t.Fatal(tc.update, tc.catalog, got, err)
		}
	}

	// An invalid update address is refused, not replaced by the catalog gateway.
	t.Setenv(catalogURLEnv, dev)
	for _, update := range []string{"ftp://mirror.example/latest", "https://user:pass@mirror.example/latest", "https://mirror.example/latest#x", "/api/v1/skill-cli/latest"} {
		t.Setenv(updateURLEnv, update)
		if _, err := upgradeManifestURL(); err == nil || !strings.Contains(err.Error(), updateURLEnv) {
			t.Fatal("invalid update address accepted", update, err)
		}
	}
}

// The upgrade command reads the manifest on the gateway of SKILL_CLI_CATALOG_URL.
// Tests point it at a local server; the release archive is the same for every
// environment, and the catalog token is not sent for it.
func TestPlatformUpgradeCommandReadsManifestFromCatalogGateway(t *testing.T) {

	// The command builds its own client from the system roots, and Windows does
	// not read SSL_CERT_FILE. The manifest is therefore served over plain HTTP
	// by a local server; the archive, which is only ever served over HTTPS, is
	// never requested here.
	hits := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits[r.URL.Path]++
		if r.Header.Get("Authorization") != "" {
			t.Error("catalog token sent to the release manifest")
		}
		if r.URL.Path != "/api/v1/skill-cli/latest" {
			w.WriteHeader(http.StatusNotFound)

			return
		}
		_, _ = w.Write([]byte(`{"version":"v0.4.0","url":"https://skill-cli.bj.bcebos.com/latest/skill-cli.tar.gz","size":123}`))
	}))
	t.Cleanup(srv.Close)

	t.Setenv("SKILL_CLI_HOME", t.TempDir())
	original := platformManifestURL
	t.Cleanup(func() { platformManifestURL = original })
	// The default must not be read while the variable is set.
	platformManifestURL = "ftp://default.invalid/latest"
	t.Setenv(updateURLEnv, "")
	t.Setenv(catalogURLEnv, srv.URL+"/api/v1/skill-configs")
	t.Setenv(catalogTokenEnv, "catalog-token-must-not-be-sent")

	run := func(args ...string) (string, error) {
		t.Helper()

		cmd := NewCommand()
		cmd.SetArgs(args)
		var out strings.Builder
		cmd.SetOut(&out)
		cmd.SetErr(&out)

		err := cmd.Execute()

		return out.String(), err
	}

	// --check reads the manifest only.
	out, err := run("upgrade", "--check")
	if err != nil || !strings.Contains(out, `"source":"platform"`) || !strings.Contains(out, `"latest":"v0.4.0"`) || !strings.Contains(out, `"status":"update_available"`) {
		t.Fatal(err, out)
	}

	// --check reads the manifest only and never downloads the archive.
	if len(hits) != 1 || hits["/api/v1/skill-cli/latest"] != 1 {
		t.Fatal("check requested another address", hits)
	}

	// The manifest serves its latest version only.
	out, err = run("upgrade", "v0.4.0")
	if err == nil || !strings.Contains(out, "only serves its latest version") {
		t.Fatal(err, out)
	}

	// The gateway does not serve the manifest yet.
	undeployed := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(undeployed.Close)
	t.Setenv(catalogURLEnv, undeployed.URL+"/api/v1/skill-configs")
	out, err = run("upgrade", "--check")
	if err == nil || !strings.Contains(out, `"code":"UPDATE_UNAVAILABLE"`) || !strings.Contains(out, "HTTP 404") {
		t.Fatal(err, out)
	}

	// A catalog address that is not HTTP(S) is refused before any request is sent.
	t.Setenv(catalogURLEnv, "ftp://gateway.example/api/v1/skills")
	out, err = run("upgrade", "--check")
	if err == nil || !strings.Contains(out, `"code":"INVALID_ARGUMENT"`) || !strings.Contains(out, "SKILL_CLI_CATALOG_URL must be an HTTP(S) address") {
		t.Fatal(err, out)
	}

	if hits["/api/v1/skill-cli/latest"] != 1 {
		t.Fatal("refused requests reached the manifest", hits)
	}

	// SKILL_CLI_UPDATE_URL takes the manifest elsewhere while the catalog
	// gateway does not serve it, and the catalog token is still not sent.
	t.Setenv(catalogURLEnv, undeployed.URL+"/api/v1/skill-configs")
	t.Setenv(updateURLEnv, srv.URL+"/api/v1/skill-cli/latest")
	out, err = run("upgrade", "--check")
	if err != nil || !strings.Contains(out, `"latest":"v0.4.0"`) || hits["/api/v1/skill-cli/latest"] != 2 {
		t.Fatal(err, out, hits)
	}

	// An invalid update address is refused before any request is sent.
	t.Setenv(updateURLEnv, "ftp://mirror.example/latest")
	out, err = run("upgrade", "--check")
	if err == nil || !strings.Contains(out, `"code":"INVALID_ARGUMENT"`) || !strings.Contains(out, "SKILL_CLI_UPDATE_URL must be an HTTP(S) URL") {
		t.Fatal(err, out)
	}
	if hits["/api/v1/skill-cli/latest"] != 2 {
		t.Fatal("refused request reached the manifest", hits)
	}
}

func TestPlatformUpgradeRealBinaryVerificationAndInstallation(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a disposable executable")
	}
	dir := t.TempDir()
	source := filepath.Join(dir, "main.go")
	code := `package main
import("fmt";"os")
func main(){if len(os.Args)>1 && os.Args[len(os.Args)-1]=="version" {fmt.Print("{\"ok\":true,\"data\":{\"version\":\"v0.4.0\"}}")}}
`
	if err := os.WriteFile(source, []byte(code), 0o600); err != nil {
		t.Fatal(err)
	}
	candidate := filepath.Join(dir, "candidate")
	if runtime.GOOS == "windows" {
		candidate += ".exe"
	}
	cmd := exec.Command("go", "build", "-o", candidate, source)
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS="+runtime.GOOS, "GOARCH="+runtime.GOARCH)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build candidate: %v %s", err, out)
	}
	binary, err := os.ReadFile(candidate)
	if err != nil {
		t.Fatal(err)
	}
	asset := platformAsset(runtime.GOOS, runtime.GOARCH)
	unlabelled := platformArchive(t, map[string]archiveMember{asset: {data: binary}}, false, "")
	// The same program built to report v0.4.0 but published as v0.5.0: its self-reported
	// version disagrees with the release, so it is refused before anything is replaced.
	e := newPlatformEndpoint(t, "", unlabelled)
	e.release = platformReleaseDocument(e, "v0.5.0", 0)
	target := platformTarget(t)
	u := newPlatformUpdater(e, target)
	u.goos, u.arch = runtime.GOOS, runtime.GOARCH
	u.validateBinary, u.probe = validateReleaseBinary, probeReleaseBinary
	_, err = runPlatformUpgrade(context.Background(), u, e.srv.URL+"/api/v1/skill-cli/latest", "", false)
	if code, _ := capability.ErrorDetails(err); code != "UPDATE_VERIFICATION_FAILED" {
		t.Fatal("version mismatch accepted", err)
	}
	if got, _ := os.ReadFile(target); string(got) != "original" {
		t.Fatal("executable was modified")
	}

	e = newPlatformEndpoint(t, "", unlabelled)
	e.release = platformReleaseDocument(e, "v0.4.0", 0)
	target = platformTarget(t)
	u = newPlatformUpdater(e, target)
	u.goos, u.arch = runtime.GOOS, runtime.GOARCH
	u.validateBinary, u.probe = validateReleaseBinary, probeReleaseBinary
	info, err := runPlatformUpgrade(context.Background(), u, e.srv.URL+"/api/v1/skill-cli/latest", "", false)
	if err != nil || info["installed"] != true {
		t.Fatal(info, err)
	}
	if err := probeReleaseBinary(context.Background(), target, "v0.4.0"); err != nil {
		t.Fatal(err)
	}
}
