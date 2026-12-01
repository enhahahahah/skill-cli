package cli

import (
	"path/filepath"
	"runtime/debug"
	"strings"
)

// Installation ownership determines whether replacing this executable is safe.
// Never silently modify a package manager's inventory or invoke an installer.
func detectInstallMethod(target, moduleVersion string) string {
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
	if moduleVersion != "" && moduleVersion != "(devel)" {
		return "go"
	}
	return "standalone"
}

func buildModuleVersion() string {
	info, ok := debug.ReadBuildInfo()
	if ok && info.Main.Path == "github.com/wolvever/skill-cli" {
		return info.Main.Version
	}
	return ""
}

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
