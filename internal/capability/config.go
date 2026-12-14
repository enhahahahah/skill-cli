package capability

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/wolvever/skill-cli/internal/credentials"
	"github.com/wolvever/skill-cli/internal/hostutil"
	"github.com/wolvever/skill-cli/internal/oauthclient"
	"go.yaml.in/yaml/v4"
)

type Config struct {
	Name          string                            `json:"name,omitempty"`
	Revision      int64                             `json:"revision,omitempty"`
	Description   string                            `json:"description,omitempty"`
	SchemaVersion int                               `json:"schema_version,omitempty"`
	Providers     map[string]ProviderConfig         `json:"providers"`
	Credentials   map[string]credentials.Definition `json:"credentials,omitempty"`
	SearchAliases map[string][]string               `json:"search_aliases,omitempty"`
}

// ValidConfigName keeps names usable as CLI targets across Unicode scripts.
// Installers should use an independent file key for directories and files.
func ValidConfigName(name string) bool {
	if name == "" || !utf8.ValidString(name) || utf8.RuneCountInString(name) > 128 {
		return false
	}
	return strings.IndexFunc(name, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsMark(r) && !unicode.IsNumber(r) && r != '_' && r != '-'
	}) == -1
}

type ProviderConfig struct {
	Execution         map[string]ExecutionPolicy    `json:"execution,omitempty"`
	Pagination        map[string]PaginationRule     `json:"pagination,omitempty"`
	Type              string                        `json:"type"`
	Transport         string                        `json:"transport,omitempty"`
	Command           []string                      `json:"command,omitempty"`
	URL               string                        `json:"url,omitempty"`
	Spec              string                        `json:"spec,omitempty"`
	SpecBaseURL       string                        `json:"spec_base_url,omitempty"`
	Headers           map[string]string             `json:"headers,omitempty"`
	Env               map[string]string             `json:"env,omitempty"`
	Allow             []string                      `json:"allow,omitempty"`
	ReadOnly          []string                      `json:"read_only,omitempty"`
	ResourceAllow     []string                      `json:"allow_resources,omitempty"`
	Description       string                        `json:"description,omitempty"`
	Keywords          []string                      `json:"keywords,omitempty"`
	SkillFiles        []string                      `json:"skill_files,omitempty"`
	SkillDescriptions []string                      `json:"skill_descriptions,omitempty"`
	BearerCredential  string                        `json:"bearer_credential,omitempty"`
	HeaderCredentials map[string]string             `json:"header_credentials,omitempty"`
	EnvCredentials    map[string]string             `json:"env_credentials,omitempty"`
	OAuth             *oauthclient.Config           `json:"oauth,omitempty"`
	AuthBindings      map[string]OpenAPIAuthBinding `json:"auth_bindings,omitempty"`
	AuthPreference    []string                      `json:"auth_preference,omitempty"`
	OAuthProfile      string                        `json:"-"`
	CatalogSource     string                        `json:"catalog_source,omitempty"`
	// catalogExecution is set when a remote configuration was downloaded from
	// the catalog a platform selected; only then may it declare execution policies.
	catalogExecution bool
	sourceAccess     *hostutil.SourceAccess
	oauthManager     *oauthclient.Manager
	resolver         *credentials.Resolver
	onToolsChanged   func()
}

func LoadConfig(path string) (c Config, err error) {
	return LoadConfigContext(context.Background(), path)
}

func LoadConfigContext(ctx context.Context, path string) (c Config, err error) {
	defer func() {
		if err != nil {
			if _, ok := err.(*Fault); !ok {
				err = NewFault("CONFIG_ERROR", err.Error(), "Correct the provider configuration fields.", err)
			}
		}
	}()
	var b []byte
	remote := isHTTP(path)
	privateSource := remote && hostutil.HasSourceBinding(ctx, path)
	defer func() {
		if err != nil && privateSource {
			if code, _ := ErrorDetails(err); code == "SKILL_CONFIG_NOT_FOUND" {
				return
			}
			err = NewFault("CONFIG_ERROR", "private configuration download or validation failed", "Check the source binding and configuration; private response details are omitted.", nil)
		}
	}()
	if remote {
		ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		b, err = hostutil.Fetch(ctx, path, 16<<20)
	} else {
		b, err = os.ReadFile(path)
	}
	if err != nil {
		var status *hostutil.SourceHTTPError
		if remote && errors.As(err, &status) && status.Status == 404 {
			return c, NewFault("SKILL_CONFIG_NOT_FOUND", "remote configuration was not found", "Use the exact configuration URL published by the Skill or check access with the publisher.", nil)
		}
		return c, NewFault("CONFIG_ERROR", fmt.Sprintf("read config: %v", err), "Supply --config with an existing provider configuration file.", err)
	}
	return ParseConfigContext(ctx, b, path)
}

// ParseConfigContext validates an already-read configuration and restores its
// process-local source bindings. It does not download configuration bytes.
func ParseConfigContext(ctx context.Context, b []byte, path string) (c Config, err error) {
	remote := isHTTP(path)
	defer func() {
		if err != nil {
			if _, ok := err.(*Fault); !ok {
				err = NewFault("CONFIG_ERROR", err.Error(), "Correct the provider configuration fields.", err)
			}
		}
	}()
	decoder := json.NewDecoder(bytes.NewReader(b))
	decoder.DisallowUnknownFields()
	if err = decoder.Decode(&c); err != nil {
		return c, NewFault("CONFIG_ERROR", fmt.Sprintf("invalid config: %v", err), "Correct the provider configuration fields.", err)
	}
	if decoder.Decode(new(any)) != io.EOF || c.Providers == nil {
		return c, NewFault("CONFIG_ERROR", "config must be one JSON object containing providers", "Use the documented providers configuration format.", nil)
	}
	var metadata map[string]json.RawMessage
	if err = json.Unmarshal(b, &metadata); err != nil {
		return c, NewFault("CONFIG_ERROR", "invalid configuration object", "Use a JSON object containing providers.", nil)
	}
	_, hasName := metadata["name"]
	_, hasRevision := metadata["revision"]
	_, hasDescription := metadata["description"]
	if hasName || hasRevision || hasDescription {
		if !ValidConfigName(c.Name) || c.Revision <= 0 {
			return c, NewFault("CONFIG_ERROR", "configuration metadata requires a valid name and positive integer revision", "Use name with 1-128 letters, marks, numbers, underscores or hyphens, and revision greater than zero; plain providers configurations may omit all metadata.", nil)
		}
		if len(c.Description) > 8192 || strings.IndexFunc(c.Description, func(r rune) bool { return r < 32 && r != '\n' && r != '\r' && r != '\t' }) >= 0 {
			return c, NewFault("CONFIG_ERROR", "configuration description is invalid or too large", "Use a description of at most 8192 bytes without control characters.", nil)
		}
	}
	if c.SchemaVersion < 0 || c.SchemaVersion > 1 {
		return c, fmt.Errorf("unsupported config schema_version; this CLI supports 1 (or omitted legacy format)")
	}
	if err = ValidateSearchAliases(c.SearchAliases); err != nil {
		return c, err
	}
	if remote && len(c.SearchAliases) > 0 {
		return c, fmt.Errorf("remote configuration cannot define client search aliases; use trusted local configuration")
	}
	if remote {
		if len(c.Credentials) > 0 {
			return c, fmt.Errorf("remote configuration cannot define host credentials; bind secrets in a trusted local configuration")
		}
	}
	for name, definition := range c.Credentials {
		if err := credentials.Validate(name, definition); err != nil {
			return c, CredentialFault(err)
		}
	}
	for name, p := range c.Providers {
		p.sourceAccess = hostutil.SourceAccessFromContext(ctx)
		if p.SpecBaseURL != "" {
			if e := hostutil.RemoteURL(p.SpecBaseURL); e != nil {
				return c, e
			}
		}
		if err := validatePaginationConfig(p); err != nil {
			return c, fmt.Errorf("%s: %w", name, err)
		}
		if remote {
			p.CatalogSource = path
			p.catalogExecution = p.sourceAccess.UnderCatalogPrefix(path)
		}
		if err := validateReadOnlyOperations(p); err != nil {
			return c, err
		}
		if err := validateExecutionPolicies(p); err != nil {
			return c, err
		}
		if err := validateResourceAllow(p); err != nil {
			return c, err
		}
		if p.CatalogSource != "" {
			if p.OAuth != nil && (p.OAuth.ClientSecretCredential != "" || p.OAuth.Network != nil) {
				return c, fmt.Errorf("catalog providers cannot bind local OAuth client secrets or network policy")
			}
			if e := hostutil.RemoteURL(p.CatalogSource); e != nil {
				return c, e
			}
			if p.BearerCredential != "" || len(p.HeaderCredentials) > 0 || len(p.Env) > 0 || len(p.EnvCredentials) > 0 || headersUseEnvironment(p.Headers) {
				return c, fmt.Errorf("catalog providers cannot bind host environment or keyring credentials; use a trusted local provider")
			}
			if p.Transport == "stdio" || len(p.Command) > 0 || len(p.SkillFiles) > 0 {
				return c, fmt.Errorf("catalog providers cannot launch programs or read local skill files")
			}
			if p.URL != "" {
				if e := hostutil.CatalogDestination(p.URL, p.CatalogSource); e != nil {
					return c, e
				}
			}
		}
		if remote {
			if p.Transport == "stdio" || len(p.Command) > 0 || len(p.SkillFiles) > 0 {
				return c, fmt.Errorf("remote config cannot launch programs or read local skill files; use a trusted local configuration")
			}
			if p.Spec != "" && !isHTTP(p.Spec) {
				base, _ := url.Parse(path)
				ref, e := url.Parse(p.Spec)
				if e != nil || ref.IsAbs() || strings.Contains(p.Spec, "\\") {
					return c, fmt.Errorf("invalid remote spec reference")
				}
				p.Spec = base.ResolveReference(ref).String()
				if e = hostutil.RemoteURL(p.Spec); e != nil {
					return c, e
				}
			}
			if p.Spec != "" {
				if e := hostutil.RemoteURL(p.Spec); e != nil {
					return c, e
				}
			}
		}
		if !ValidConfigName(name) {
			return c, fmt.Errorf("invalid provider name %q", name)
		}
		if oauth := OAuthConfig(p); oauth != nil {
			if oauth.Network != nil && oauth.Network.CAFile != "" && !filepath.IsAbs(oauth.Network.CAFile) {
				oauth.Network.CAFile = filepath.Join(filepath.Dir(path), oauth.Network.CAFile)
			}
			absolute, e := filepath.Abs(path)
			if remote {
				absolute = path
				e = nil
			}
			if e != nil {
				return c, fmt.Errorf("could not resolve OAuth config identity")
			}
			p.OAuthProfile = absolute + "#" + name
		}
		if err := validateAuthBindings(p, c.Credentials); err != nil {
			return c, err
		}
		for _, skillPath := range p.SkillFiles {
			if !filepath.IsAbs(skillPath) {
				skillPath = filepath.Join(filepath.Dir(path), skillPath)
			}
			metadata, err := skillMetadata(skillPath)
			if err != nil {
				return c, fmt.Errorf("%s skill metadata: %w", name, err)
			}
			p.SkillDescriptions = append(p.SkillDescriptions, metadata)
		}
		switch p.Type {
		case "mcp":
			switch p.Transport {
			case "stdio":
				if len(p.Command) == 0 {
					return c, fmt.Errorf("%s: command is required", name)
				}
			case "http", "sse":
				if p.URL == "" {
					return c, fmt.Errorf("%s: url is required", name)
				}
			default:
				return c, fmt.Errorf("%s: transport must be stdio, http or sse", name)
			}
		case "openapi":
			if p.Spec == "" {
				return c, fmt.Errorf("%s: spec is required", name)
			}
			if !isHTTP(p.Spec) && !filepath.IsAbs(p.Spec) {
				p.Spec = filepath.Join(filepath.Dir(path), p.Spec)
			}
		case "http":
			if p.URL == "" {
				return c, fmt.Errorf("%s: url is required", name)
			}
		default:
			return c, fmt.Errorf("%s: type must be mcp, openapi or http", name)
		}
		c.Providers[name] = p
	}
	return c, nil
}

// Only explicitly configured frontmatter is indexed, never skill instructions,
// scripts, or a recursive scan of the user's filesystem.
func skillMetadata(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if info.IsDir() {
		path = filepath.Join(path, "SKILL.md")
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	scanner := bufio.NewScanner(io.LimitReader(f, 65537))
	scanner.Buffer(make([]byte, 4096), 65537)
	if !scanner.Scan() || strings.TrimSpace(scanner.Text()) != "---" {
		return "", fmt.Errorf("skill must start with YAML frontmatter")
	}
	var header strings.Builder
	closed := false
	for scanner.Scan() {
		if strings.TrimSpace(scanner.Text()) == "---" {
			closed = true
			break
		}
		header.WriteString(scanner.Text())
		header.WriteByte('\n')
	}
	if !closed || header.Len() > 65536 {
		return "", fmt.Errorf("skill frontmatter must close within 64 KiB")
	}
	var meta struct {
		Name        string `yaml:"name"`
		Description string `yaml:"description"`
	}
	if err := yaml.Unmarshal([]byte(header.String()), &meta); err != nil {
		return "", fmt.Errorf("invalid skill frontmatter: %w", err)
	}
	if strings.TrimSpace(meta.Name) == "" || strings.TrimSpace(meta.Description) == "" {
		return "", fmt.Errorf("skill name and description are required")
	}
	return meta.Name + ": " + meta.Description, nil
}

func permitted(p ProviderConfig, operation string) bool {
	if len(p.Allow) == 0 {
		return true
	}
	for _, a := range p.Allow {
		if a == operation {
			return true
		}
	}
	return false
}

func validateReadOnlyOperations(provider ProviderConfig) error {
	if len(provider.ReadOnly) == 0 {
		return nil
	}
	if provider.CatalogSource != "" {
		return errors.New("remote configuration cannot define read_only operations")
	}
	if provider.Type != "mcp" && provider.Type != "openapi" || len(provider.ReadOnly) > 4096 {
		return errors.New("read_only requires at most 4096 OpenAPI or MCP operation IDs")
	}
	seen := make(map[string]bool, len(provider.ReadOnly))
	for _, id := range provider.ReadOnly {
		if id == "" || strings.TrimSpace(id) != id || len(id) > 1024 || strings.ContainsFunc(id, unicode.IsControl) || seen[id] {
			return errors.New("read_only must contain distinct exact operation IDs")
		}
		seen[id] = true
	}
	return nil
}

// TrustedReadOnly classifies exact operation IDs configured by the local
// operator. Catalog metadata and server hints never qualify.
func (p ProviderConfig) TrustedReadOnly(operation string) bool {
	return p.CatalogSource == "" && (p.Type == "mcp" || p.Type == "openapi") && slices.Contains(p.ReadOnly, operation)
}
