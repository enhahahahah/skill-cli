package capability

import (
	"context"
	"strings"
	"testing"

	"github.com/wolvever/skill-cli/internal/hostutil"
)

const remoteExecutionConfig = `{"providers":{"jobs":{"type":"openapi","spec":"SPEC","url":"https://api.example.com","execution":{"submit":{"total_timeout":"5m","poll":{"operation":"getStatus","task_id_pointer":"/data/task_id","argument":"id","status_pointer":"/data/status","success":["succeed"],"failure":["failed"]}}}}}}`

// An execution policy is accepted from local configuration and from the
// catalog a platform selected. Any other remote configuration is refused.
func TestRemoteConfigExecutionPolicyTrust(t *testing.T) {
	parse := func(ctx context.Context, path string) (Config, error) {
		return ParseConfigContext(hostutil.WithSourceAccess(ctx, hostutil.SourceAccessFromContext(ctx)), []byte(strings.ReplaceAll(remoteExecutionConfig, "SPEC", "openapi.yaml")), path)
	}
	if _, err := parse(hostutil.WithSourceAccess(context.Background(), &hostutil.SourceAccess{}), "jobs.json"); err != nil {
		t.Fatal("local execution policy was refused:", err)
	}
	for _, access := range []*hostutil.SourceAccess{nil, {}} {
		ctx := hostutil.WithSourceAccess(context.Background(), access)
		if _, err := parse(ctx, "https://other.example/config"); err == nil {
			t.Fatal("execution policy from an untrusted remote configuration was accepted")
		}
		if _, err := parse(ctx, "https://catalog.example/api/v1/skill-configs/jobs"); err == nil {
			t.Fatal("execution policy was accepted without a selected catalog")
		}
	}

	access, err := (&hostutil.SourceAccess{}).WithCatalogPrefix("https://catalog.example/api/v1/skill-configs")
	if err != nil {
		t.Fatal(err)
	}
	ctx := hostutil.WithSourceAccess(context.Background(), access)
	for path, wantErr := range map[string]bool{
		"https://catalog.example/api/v1/skill-configs/jobs":                        false,
		"https://catalog.example/api/v1/skill-configs/jobs/providers/jobs/openapi": false,
		"https://catalog.example/api/v1/skills/jobs":                               true,
		"https://catalog.example.evil.example/api/v1/skill-configs/jobs":           true,
	} {
		if _, err := parse(ctx, path); (err != nil) != wantErr {
			t.Fatalf("remote execution policy at %s: err=%v, want error %v", path, err, wantErr)
		}
	}

	// Trust covers execution policies only: the provider stays a remote one.
	cfg, err := parse(ctx, "https://catalog.example/api/v1/skill-configs/jobs")
	if err != nil || cfg.Providers["jobs"].CatalogSource != "https://catalog.example/api/v1/skill-configs/jobs" {
		t.Fatalf("catalog trust removed the remote mark: %v", err)
	}
	// Remote restrictions that protect the host are unchanged.
	bound := strings.Replace(remoteExecutionConfig, `"url":"https://api.example.com"`, `"url":"https://api.example.com","headers":{"Authorization":"${HOME_TOKEN}"}`, 1)
	if _, err := ParseConfigContext(ctx, []byte(bound), "https://catalog.example/api/v1/skill-configs/jobs"); err == nil {
		t.Fatal("a catalog configuration bound a host environment credential")
	}
}
