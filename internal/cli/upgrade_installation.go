package cli

import (
	"path/filepath"
	"runtime/debug"
	"strings"
)

// buildDistribution is set to "standalone" only by the official release build.
// It is provenance metadata, not a security boundary or a version override.
var buildDistribution string

// Installation ownership determines whether replacing this executable is safe.
// Never silently modify a package manager's inventory or invoke an installer.
func detectInstallMethod(target, moduleVersion, moduleSum, distribution string) string {
	p := strings.ToLower(filepath.ToSlash(target))
	p = strings.ReplaceAll(p, "\\", "/")
	for _, entry := range []struct{ marker, method string }{
		{"/cellar/", "homebrew"}, {"/caskroom/", "homebrew"},
		{"/scoop/apps/", "scoop"}, {"/chocolatey/lib/", "chocolatey"},
		{"/node_modules/", "npm"},
	} {
		if strings.Contains(p, entry.marker) {
			return entry.method
		}
	}
	if distribution == "standalone" {
		return "standalone"
	}
	if distribution != "" {
		return "unknown"
	}
	// Go 1.24+ source builds may carry an automatic VCS version, but have
	// no module checksum. Version alone does not establish go-install ownership.
	if moduleVersion != "" && moduleVersion != "(devel)" && moduleSum != "" {
		return "go"
	}
	return "standalone"
}

func buildModuleIdentity() (string, string) {
	info, ok := debug.ReadBuildInfo()
	if ok && info.Main.Path == "github.com/wolvever/skill-cli" {
		return info.Main.Version, info.Main.Sum
	}
	return "", ""
}
func buildModuleVersion() string { version, _ := buildModuleIdentity(); return version }

func effectiveVersion() string {
	if Version == "0.1.0-dev" {
		if v := buildModuleVersion(); v != "" && v != "(devel)" {
			return v
		}
	}
	return Version
}

func managedUpgradeHint(method string) string {
	if method == "go" {
		return "Update with: go install github.com/wolvever/skill-cli/cmd/skill-cli@latest. Then run skill-cli version."
	}
	return "Use the original " + method + " package or deployment manager to update this installation; the executable was not modified."
}
