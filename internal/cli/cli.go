package cli

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/spf13/cobra"
	"github.com/wolvever/skill-cli/internal/capability"
	"github.com/wolvever/skill-cli/internal/catalog"
	"github.com/wolvever/skill-cli/internal/credentials"
	"github.com/wolvever/skill-cli/internal/hostutil"
	"github.com/wolvever/skill-cli/internal/oauthclient"
	"github.com/wolvever/skill-cli/internal/taskqueue"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"time"
)

var Version = "0.1.0-dev"

type options struct {
	providerSource                   string
	bundleName                       string
	configExplicit                   bool
	profileExplicit                  bool
	catalogOAuth                     *oauthclient.Config
	transfer                         *transferFlags
	catalogTokenEnv                  string
	invocationID, approvalCredential string
	taskRecoveryID                   string
	tasksEnabled                     bool
	describeCompact                  bool
	taskOptions                      taskqueue.Options
	sourceAccess                     *hostutil.SourceAccess

	profile, profileID                                string
	outputFile                                        string
	selectPaths                                       []string
	overwriteOutput, storeResult, invocationAttempted bool
	maxOutputBytes, resultQuota                       int64
	resultTTL                                         time.Duration
	config, gateway, tokenEnv                         string
	adminTokenEnv                                     string
	catalogURL, catalogCredential, catalogCursor      string
	timeout                                           time.Duration
	maxBytes                                          int64
	credentialStore                                   credentials.Store
	catalogTTL, providerTimeout                       time.Duration
	discoveryConcurrency                              int
	catalogMaxBytes                                   int64
	pretty, trace                                     bool
	proxy, noProxy                                    string
}

// interruptContext turns Ctrl+C into ordinary context cancellation. Go 1.26
// cancels signal.NotifyContext with a signal-specific cause, which downstream
// checks for context.Canceled would report as a request error such as
// INVALID_ARGUMENT instead of CANCELLED.
func interruptContext() (context.Context, context.CancelFunc) {
	signals, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	ctx, cancel := context.WithCancel(context.WithoutCancel(signals))
	done := make(chan struct{})
	go func() {
		defer close(done)
		select {
		case <-signals.Done():
			cancel()
		case <-ctx.Done():
		}
	}()
	return ctx, func() {
		stop()
		cancel()
		<-done
	}
}

func Run() int {
	ctx, cancel := interruptContext()
	defer cancel()
	root := NewCommand()
	if command, err := root.ExecuteContextC(ctx); err != nil {
		var printed *printedError
		if !errors.As(err, &printed) {
			var fault *capability.Fault
			if !errors.As(err, &fault) && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
				err = capability.InvalidArgument(err.Error())
			}
			if streamEnabled(command) {
				_ = printStreamError(command, nil, err)
			} else {
				pretty, _ := root.PersistentFlags().GetBool("pretty")
				fmt.Fprintln(os.Stdout, string(formatJSON(capability.Encode(nil, err), pretty)))
			}
		}
		return 1
	}
	return 0
}
func NewCommand() *cobra.Command {
	return newCommandWithStore(credentials.DefaultStore())
}
func newCommandWithStore(store credentials.Store) *cobra.Command {
	o := &options{credentialStore: store}
	root := &cobra.Command{Use: "skill-cli", Short: "Discover, inspect and invoke MCP tools and HTTP APIs", Version: effectiveVersion(), SilenceUsage: true, SilenceErrors: true}
	var configOut, configDigest string
	root.Args = cobra.NoArgs
	root.RunE = configSnapshot(o, &configOut, &configDigest)
	root.Flags().StringVar(&configOut, "out", "", "Atomically save the selected provider configuration to a local file (without a subcommand)")
	root.Flags().StringVar(&configDigest, "sha256", "", "Expected SHA-256 of normalized configuration snapshot; requires --out")
	root.Long = `One CLI for progressive capability discovery and JSON invocation.

Start with list, search, describe, then call. Operational results are one JSON
envelope on stdout: {"ok":true,"data":...} or {"ok":false,"error":...}.
Failures exit 1, including MCP isError results. With call -N, stdout carries the
stream and errors go to stderr. Help and version are plain text.
Calls are never automatically replayed. A timeout may have an unknown outcome.`
	root.PersistentFlags().StringVar(&o.profile, "profile", "", "Use a named profile instead of the saved active profile")
	root.PersistentFlags().StringVar(&o.catalogURL, "catalog", "", "Advanced skill invocation service, e.g. https://gateway.example.com/api/v1/skills")
	root.PersistentFlags().StringVar(&o.catalogTokenEnv, "catalog-token-env", "", "Environment variable containing a temporary gateway token; exclusive with catalog-credential")
	root.PersistentFlags().StringVar(&o.catalogCredential, "catalog-credential", "", "Secret store alias for the gateway bearer token")
	root.PersistentFlags().StringVar(&o.config, "config", "skill-cli.json", "Select an installed configuration, local file or complete HTTP(S) configuration URL")
	var conf string
	root.PersistentFlags().StringVar(&conf, "conf", "", "Short form of --config")
	root.PersistentFlags().StringVar(&o.proxy, "proxy", "", "HTTP(S) proxy override; credentials in the URL are not accepted")
	root.PersistentFlags().StringVar(&o.noProxy, "no-proxy", "", "Comma-separated proxy bypass hosts/domains/IP ranges")
	root.PersistentFlags().BoolVar(&o.trace, "trace", false, "Emit a bounded invocation trace on stderr, without arguments or credentials")
	addOutputFlags(root, o)
	root.PersistentFlags().BoolVar(&o.pretty, "pretty", false, "Indent JSON output for reading; compact JSON remains the default for agents")
	root.PersistentFlags().StringVar(&o.gateway, "gateway", "", "Invoke through a trusted gateway URL; no local provider config required")
	root.PersistentFlags().StringVar(&o.tokenEnv, "gateway-token-env", "SKILL_CLI_GATEWAY_TOKEN", "Environment variable holding the gateway bearer token")
	root.PersistentFlags().DurationVar(&o.timeout, "timeout", 30*time.Second, "Total request deadline, including discovery and connection")
	root.PersistentFlags().Int64Var(&o.maxBytes, "max-bytes", 16<<20, "Maximum JSON input/output and HTTP response bytes")
	root.PersistentFlags().DurationVar(&o.catalogTTL, "catalog-ttl", 0, "In-memory public catalog TTL; 0 keeps live discovery (configure on the gateway host)")
	root.PersistentFlags().Int64Var(&o.catalogMaxBytes, "catalog-max-bytes", 16<<20, "Total serialized in-memory catalog budget on the runtime host")
	root.PersistentFlags().IntVar(&o.discoveryConcurrency, "discovery-concurrency", 4, "Maximum parallel provider discovery operations, 1-32")
	root.PersistentFlags().DurationVar(&o.providerTimeout, "provider-timeout", 10*time.Second, "Per-provider metadata deadline; 0 uses only the overall request deadline")
	root.PersistentPreRunE = func(c *cobra.Command, _ []string) (result error) {
		if streamEnabled(c) {
			defer func() { result = printStreamError(c, nil, result) }()
			if err := validateStreamOutput(c); err != nil {
				return err
			}
		}
		if c != root && (root.Flags().Changed("out") || root.Flags().Changed("sha256")) {
			return capability.InvalidArgument("configuration --out/--sha256 must be used without a subcommand")
		}
		o.taskRecoveryID = ""
		o.invocationAttempted = false
		if c.Name() == "capabilities" {
			if o.outputFile != "" || o.storeResult {
				return capability.InvalidArgument("capabilities does not persist output; use shell redirection for this public command contract")
			}
			if o.maxBytes < 1 || o.maxBytes > 1<<30 {
				return capability.InvalidArgument("invalid max-bytes")
			}
			return validateOutput(o)
		}
		if !streamEnabled(c) && !transferActive(c, o) {
			if err := validateOutput(o); err != nil {
				return err
			}
		}
		o.profileExplicit = c.Flags().Changed("profile")
		if o.profileExplicit && !validProfileName(o.profile) {
			return capability.InvalidArgument("invalid profile name")
		}
		s, selected, err := readSelectedSettings(o.profile)
		if err == nil {
			o.profile = selected.Name
			o.profileID = selected.ID
		}
		if err != nil && (c.Flags().Changed("profile") || (c.Name() != "version" && c.Name() != "upgrade")) {
			return capability.NewFault("CONFIG_ERROR", "cannot read client settings", "Check the settings.json in SKILL_CLI_HOME or the OS user config directory.", nil)
		}
		sourceBindings := s.SourceAuth
		// These local-only commands must remain usable to inspect/repair settings.
		localOnly := c.Name() == "version" || c.Name() == "upgrade" || (c.Parent() != nil && c.Parent().Name() == "source-auth")
		if localOnly {
			sourceBindings = nil
		}
		var catalogAddress string
		if !localOnly {
			sourceBindings, err = withCatalogBinding(sourceBindings)
			if err != nil {
				return err
			}
			catalogAddress = os.Getenv(catalogURLEnv)
		}
		access, sourceErr := hostutil.NewSourceAccess(sourceBindings, o.credentialStore)
		if sourceErr != nil {
			return capability.InvalidArgument(sourceErr.Error())
		}
		// Configurations downloaded from the catalog at catalogURLEnv may
		// declare execution policies. Other remote sources may not.
		if catalogAddress != "" {
			if access, sourceErr = access.WithCatalogPrefix(catalogAddress); sourceErr != nil {
				return capability.InvalidArgument(catalogURLEnv + " must be an HTTP(S) address without user info, query or fragment")
			}
		}
		o.sourceAccess = access
		c.SetContext(hostutil.WithSourceAccess(c.Context(), access))
		configExplicit := c.Flags().Changed("config") || c.Flags().Changed("conf")
		if c.Flags().Changed("conf") {
			if c.Flags().Changed("config") {
				return capability.InvalidArgument("choose --conf or --config")
			}
			o.config = conf
		}
		if err := setConfigSelection(o, o.config, configExplicit); err != nil {
			return err
		}
		for parent := c; parent != nil; parent = parent.Parent() {
			if parent.Name() == "catalog" && !c.Flags().Changed("catalog") && !o.configExplicit && o.gateway == "" {
				o.catalogURL = s.CatalogSource
				break
			}
		}
		if !c.Flags().Changed("catalog-credential") && !c.Flags().Changed("catalog-token-env") && o.catalogURL != "" && strings.TrimRight(o.catalogURL, "/") == strings.TrimRight(s.CatalogSource, "/") {
			o.catalogCredential = s.CatalogCredential
			o.catalogTokenEnv = s.CatalogTokenEnv
			o.catalogOAuth = s.CatalogOAuth
		}
		// --catalog selects the catalog configured in catalogURLEnv: its token
		// variable is used only when no other catalog credential source was
		// selected, by flag or in settings.json.
		if o.catalogTokenEnv == "" && o.catalogCredential == "" && o.catalogOAuth == nil && sameCatalogURL(o.catalogURL) {
			o.catalogTokenEnv = catalogTokenEnv
		}
		if o.catalogTokenEnv != "" && (o.catalogCredential != "" || !credentials.ValidEnv(o.catalogTokenEnv)) {
			return capability.InvalidArgument("choose exactly one catalog-credential or valid catalog-token-env")
		}
		if o.catalogURL != "" && (o.gateway != "" || o.configExplicit) {
			return capability.InvalidArgument("--catalog cannot combine with --gateway or explicit --config")
		}
		if c.Flags().Changed("conf") && o.gateway != "" {
			return capability.InvalidArgument("--conf cannot combine with --gateway")
		}
		if !c.Flags().Changed("proxy") {
			o.proxy = s.Proxy
		}
		if !c.Flags().Changed("no-proxy") {
			o.noProxy = s.NoProxy
		}
		if err = hostutil.SetProxy(o.proxy, o.noProxy); err != nil {
			return capability.InvalidArgument(err.Error())
		}
		if o.timeout <= 0 || o.maxBytes <= 0 || o.maxBytes > 1<<30 {
			return capability.InvalidArgument("timeout must be positive and max-bytes must be between 1 and 1073741824")
		}
		if o.catalogTTL < 0 || o.providerTimeout < 0 || o.discoveryConcurrency < 1 || o.discoveryConcurrency > 32 || o.catalogMaxBytes < 1 || o.catalogMaxBytes > 1<<30 {
			return capability.InvalidArgument("catalog TTL/provider timeout must be nonnegative; discovery concurrency 1-32; catalog max bytes 1-1073741824")
		}
		if (o.invocationID != "" || o.approvalCredential != "") && (o.catalogURL == "" || c.Name() != "call") {
			return capability.InvalidArgument("invocation-id and approval-credential require a remote catalog call")
		}
		if o.invocationID != "" && !catalog.ValidInvocationID(o.invocationID) {
			return capability.InvalidArgument("invocation-id must be inv_ followed by32 lowercase hex digits")
		}
		if streamEnabled(c) {
			return nil
		}
		return preflightOutput(c.Context(), o)
	}
	root.AddCommand(&cobra.Command{Use: "stats", Short: "Read in-memory counters from an authenticated local gateway", Args: cobra.NoArgs, RunE: func(c *cobra.Command, _ []string) error {
		if o.gateway == "" {
			return capability.InvalidArgument("stats requires --gateway")
		}
		return execute(c, o, capability.Request{Action: "stats"})
	}})
	var listLimit int
	var listFull bool
	var listRefresh bool
	var listTools, listBestEffort bool
	list := &cobra.Command{Use: "list [provider]", Short: "List providers, or concise operations without schemas", Args: cobra.MaximumNArgs(1), RunE: func(c *cobra.Command, a []string) error {
		r := capability.Request{Action: "list", Limit: listLimit, Full: listFull, Refresh: listRefresh, AllTools: listTools, BestEffort: listBestEffort}
		if len(a) > 0 {
			r.Target = a[0]
		}
		return execute(c, o, r)
	}}
	list.Flags().StringVar(&o.catalogCursor, "cursor", "", "Remote catalog continuation cursor")
	list.Flags().IntVar(&listLimit, "limit", 0, "Maximum entries sorted by ID (0 returns all)")
	list.Flags().BoolVar(&listFull, "full", false, "Include complete descriptions and annotations, without schemas")
	list.Flags().BoolVar(&listRefresh, "refresh", false, "Bypass catalog cache; reload an OpenAPI spec")
	list.Flags().BoolVar(&listTools, "tools", false, "Discover tools across all configured providers; connects to remote servers")
	list.Flags().BoolVar(&listBestEffort, "best-effort", false, "With --tools, return healthy tools plus completeness and provider failures")
	search := &cobra.Command{Use: "search <text>", Short: "Rank tools using names, descriptions, arguments and skill metadata", Args: cobra.ExactArgs(1)}
	var provider string
	var limit int
	var match string
	var full bool
	var bestEffort bool
	var providersOnly, searchRefresh, searchReadOnly bool
	search.Flags().StringVar(&o.catalogCursor, "cursor", "", "Remote catalog continuation cursor")
	search.Flags().StringVar(&provider, "provider", "", "Search only this provider")
	search.Flags().IntVar(&limit, "limit", 10, "Maximum returned operations (0 returns all)")
	search.Flags().StringVar(&match, "match", "ranked", "ranked (local BM25) or substring (legacy ID order)")
	search.Flags().BoolVar(&full, "full", false, "Include complete descriptions and annotations, without schemas")
	search.Flags().BoolVar(&bestEffort, "best-effort", false, "Return data.items plus completeness and failed-provider codes when discovery is partial")
	search.Flags().BoolVar(&providersOnly, "providers", false, "Search configured provider/skill descriptions without opening any server")
	search.Flags().BoolVar(&searchRefresh, "refresh", false, "Bypass catalog cache; reload an OpenAPI spec")
	search.Flags().BoolVar(&searchReadOnly, "read-only", false, "Search only operation IDs classified as read-only in trusted local config")
	search.MarkFlagsMutuallyExclusive("providers", "best-effort")
	search.MarkFlagsMutuallyExclusive("providers", "refresh")
	search.MarkFlagsMutuallyExclusive("providers", "read-only")
	search.RunE = func(c *cobra.Command, a []string) error {
		return execute(c, o, capability.Request{Action: "search", Target: provider, Query: a[0], Limit: limit, Match: match, Full: full, BestEffort: bestEffort, ProvidersOnly: providersOnly, Refresh: searchRefresh, ReadOnly: searchReadOnly})
	}
	var describeRefresh bool
	describe := &cobra.Command{Use: "describe [provider[.operation]]", Short: "Inspect safe configuration metadata, a provider brief or one operation schema", Args: cobra.MaximumNArgs(1), RunE: func(c *cobra.Command, a []string) error {
		target := ""
		if len(a) > 0 {
			target = a[0]
		}
		if o.describeCompact {
			provider, operation, _ := strings.Cut(target, ".")
			if o.gateway != "" || o.catalogURL != "" || provider == "" || operation == "" {
				return capability.InvalidArgument("--compact requires a native describe provider.operation command")
			}
		}
		if o.catalogURL == "" && o.gateway == "" && !strings.Contains(target, ".") {
			return describeConfiguration(c, o, target, describeRefresh)
		}
		if target == "" {
			return capability.InvalidArgument("advanced gateway/catalog describe requires a provider or operation target")
		}
		return execute(c, o, capability.Request{Action: "describe", Target: target, Refresh: describeRefresh})
	}}
	describe.Flags().BoolVar(&describeRefresh, "refresh", false, "Bypass catalog cache; reload an OpenAPI spec")
	describe.Flags().BoolVar(&o.describeCompact, "compact", false, "Summarize one operation's inputs and authentication")
	call := unifiedCallCommand(o)
	serve := &cobra.Command{Use: "serve", Short: "Run a loopback gateway retaining MCP sessions (single principal)", Args: cobra.NoArgs}
	var listen string
	serve.Flags().StringVar(&listen, "listen", "127.0.0.1:7331", "Loopback listening address; token environment variable is required")
	serve.Flags().StringVar(&o.adminTokenEnv, "reload-token-env", "SKILL_CLI_GATEWAY_ADMIN_TOKEN", "Optional distinct admin token environment variable enabling local configuration reload")
	addTaskServeFlags(serve, o)
	serve.RunE = func(c *cobra.Command, _ []string) error {
		if o.gateway != "" || o.catalogURL != "" {
			return errors.New("serve requires local config; omit --gateway and --catalog")
		}
		return serveGateway(c.Context(), o, listen, c.ErrOrStderr())
	}
	root.AddCommand(doctorCommand(o), capabilitiesCommand(o), gatewayCommand(o), catalogCommand(o), list, search, describe, call, serve, authCommand(o), configCommand(o), proxyCommand(o), upgradeCommand(o), updateCommand(o), unifiedImportCommand(o))
	root.AddCommand(&cobra.Command{Use: "version", Short: "Print CLI version and platform as JSON", Args: cobra.NoArgs, RunE: func(c *cobra.Command, _ []string) error { return printResult(c, o, versionInfo(), nil) }})
	root.AddCommand(resultCommand(o))
	root.AddCommand(taskCommand(o))
	root.AddCommand(mcpResourceCommand(o))
	root.AddCommand(localTaskWorkerCommand(o))
	return root
}
func readArgs(s string, stdin io.Reader, limit int64) (map[string]any, error) {
	b, err := readJSON(s, stdin, limit)
	if err != nil {
		return nil, err
	}
	var args map[string]any
	decoder := json.NewDecoder(bytes.NewReader(b))
	decoder.UseNumber()
	if err = decoder.Decode(&args); err != nil || args == nil {
		return nil, capability.InvalidArgument("arguments must be one valid JSON object; use --args @file or --args - to avoid shell quoting")
	}
	return args, nil
}
func readJSON(s string, stdin io.Reader, limit int64) (json.RawMessage, error) {
	var reader io.Reader = strings.NewReader(s)
	if s == "-" {
		reader = stdin
	} else if strings.HasPrefix(s, "@") {
		f, err := os.Open(s[1:])
		if err != nil {
			return nil, err
		}
		defer f.Close()
		reader = f
	}
	b, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, capability.InvalidArgument("JSON input exceeds max-bytes")
	}
	if !json.Valid(b) {
		return nil, capability.InvalidArgument("input must be a single valid JSON value; use @file or - for stdin to avoid shell quoting")
	}
	return json.RawMessage(b), nil
}
func execute(c *cobra.Command, o *options, req capability.Request) (result error) {
	o.invocationAttempted = req.Action == "call" || req.Action == "request"
	started := time.Now()
	requestID := hostutil.NewRequestID()
	if o.trace {
		defer func() { writeTrace(c.ErrOrStderr(), requestID, req.Action, time.Since(started), result) }()
	}
	parent := hostutil.WithRequestID(c.Context(), requestID)
	var ctx context.Context
	var cancel context.CancelFunc
	if req.Action == "call" && o.gateway == "" && o.catalogURL == "" && !c.Flags().Changed("timeout") {
		// Select the default deadline once the local operation policy is known.
		ctx, cancel = context.WithCancel(parent)
	} else {
		ctx, cancel = context.WithTimeout(parent, o.timeout)
	}
	defer cancel()
	var data any
	var err error
	if o.catalogURL == "" && o.catalogCursor != "" {
		return printResult(c, o, nil, capability.InvalidArgument("--cursor requires remote catalog mode"))
	}
	if o.catalogURL != "" {
		if (req.Action == "search" || (req.Action == "list" && req.Target == "")) && !c.Flags().Changed("limit") {
			req.Limit = 5
		}
		data, err = executeCatalog(ctx, o, req)
	} else if o.gateway != "" {
		data, err = remote(ctx, o, req)
	} else {
		if req.Action == "describe" && o.describeCompact {
			ctx = capability.WithDescribeLocations(ctx)
		}
		data, err = executeLocal(ctx, o, req)
		if data == nil && err != nil {
			data = configurationSelectionCandidates(o, err)
		}
		if err == nil && req.Action == "describe" && o.describeCompact {
			if description, ok := data.(operationDescription); ok {
				data = compactOperation(description.Capability)
			}
		}
	}
	return printResult(c, o, data, err)
}
func printResult(c *cobra.Command, o *options, data any, err error) error {
	return printOutput(c, o, capability.Encode(data, err), err)
}

func formatJSON(b []byte, pretty bool) []byte {
	if !pretty {
		return b
	}
	var out bytes.Buffer
	if json.Indent(&out, b, "", "  ") != nil {
		return b
	}
	return out.Bytes()
}

type printedError struct{ error }

func (e *printedError) Unwrap() error { return e.error }

func gatewayURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return errors.New("invalid gateway URL")
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && net.ParseIP(u.Hostname()).IsLoopback()) {
		return errors.New("gateway requires HTTPS, or HTTP with a loopback IP")
	}
	return nil
}
func remote(ctx context.Context, o *options, r capability.Request) (any, error) {
	if err := gatewayURL(o.gateway); err != nil {
		return nil, err
	}
	token := os.Getenv(o.tokenEnv)
	if len(token) < 24 {
		return nil, errors.New("gateway token must contain at least 24 characters")
	}
	b, err := json.Marshal(r)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", strings.TrimRight(o.gateway, "/")+"/v1/invoke", bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	hostutil.SetRequestID(req)
	client := &http.Client{Transport: hostutil.Transport(), CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("gateway redirect refused") }}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, o.maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > o.maxBytes {
		return nil, errors.New("gateway response exceeds max-bytes")
	}
	var e capability.Envelope
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	if err = decoder.Decode(&e); err != nil || decoder.Decode(new(any)) != io.EOF {
		return nil, errors.New("gateway returned invalid JSON")
	}
	var data any = e.Data
	if e.Meta != nil {
		data = capability.WithMetadata{Data: e.Data, Meta: e.Meta}
	}
	if !e.OK {
		code := e.Code
		if code == "" {
			code = "UPSTREAM_ERROR"
		}
		return data, capability.NewFault(code, fmt.Sprintf("gateway: %s", e.Error), e.Hint, nil)
	}
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("gateway HTTP %d", resp.StatusCode)
	}
	return data, nil
}
func serveGateway(ctx context.Context, o *options, listen string, logs io.Writer) error {
	host, _, err := net.SplitHostPort(listen)
	if err != nil || !net.ParseIP(host).IsLoopback() {
		return errors.New("serve must bind to a loopback IP address")
	}
	token := os.Getenv(o.tokenEnv)
	if len(token) < 24 {
		return errors.New("set the gateway token environment variable to at least 24 random characters")
	}
	cfg, err := loadSelectedConfig(ctx, o)
	if err != nil {
		return err
	}
	runtime := newRuntime(cfg, o)
	holder := newGatewayRuntime(runtime)
	defer holder.Close()
	if o.tasksEnabled {
		if o.maxBytes < 4096 {
			return capability.InvalidArgument("tasks require serve max-bytes of at least4096")
		}
		limits := o.taskOptions
		limits.MaxResultBytes = o.maxBytes - 2048
		jobs, e := taskqueue.New(limits, func() (taskqueue.Lease, error) { return holder.acquire() })
		if e != nil {
			return capability.InvalidArgument(e.Error())
		}
		holder.tasks = jobs
	}
	adminToken := os.Getenv(o.adminTokenEnv)
	if adminToken != "" && (len(adminToken) < 24 || adminToken == token) {
		return errors.New("admin reload token must be distinct from the invocation token and at least 24 characters")
	}
	listener, err := net.Listen("tcp", listen)
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: reloadableGatewayHandler(holder, o, token, adminToken, listener.Addr().String(), o.config), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: o.timeout, WriteTimeout: o.timeout + 5*time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16 << 10}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(listener) }()
	fmt.Fprintln(logs, "skill-cli gateway listening on", listener.Addr())
	select {
	case err = <-done:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		err = srv.Shutdown(shutdown)
		if err != nil {
			_ = srv.Close()
		}
		return err
	}
}
func gatewayHandler(runtime *capability.Runtime, o *options, token, host string) http.Handler {
	return invocationHandler(runtime.Execute, o, token, host)
}
func invocationHandler(execute func(context.Context, capability.Request) (any, error), o *options, token, host string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/invoke", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		send := func(status int, data any, err error) {
			var fault *capability.Fault
			if err != nil && !errors.As(err, &fault) {
				code := "UPSTREAM_ERROR"
				hint := "Inspect the request and gateway configuration."
				switch status {
				case 400, 405:
					code = "INVALID_ARGUMENT"
				case 401:
					code = "AUTH_FAILED"
				case 403:
					code = "PERMISSION_DENIED"
				case 413:
					code = "RESPONSE_TOO_LARGE"
				}
				err = capability.NewFault(code, err.Error(), hint, err)
			}
			b := capability.Encode(data, err)
			if int64(len(b)) > o.maxBytes {
				status = 413
				b = capability.Encode(nil, errors.New("gateway result exceeds max-bytes"))
			}
			w.WriteHeader(status)
			_, _ = w.Write(b)
		}
		if r.Host != host {
			send(403, nil, errors.New("unexpected gateway Host"))
			return
		}
		if r.Method != "POST" {
			send(405, nil, errors.New("POST required"))
			return
		}
		if r.Header.Get("Origin") != "" {
			send(403, nil, errors.New("browser origins are not accepted"))
			return
		}
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+token)) != 1 {
			send(401, nil, errors.New("invalid gateway token"))
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, o.maxBytes)
		dec := json.NewDecoder(r.Body)
		dec.UseNumber()
		dec.DisallowUnknownFields()
		var request capability.Request
		if err := dec.Decode(&request); err != nil {
			send(400, nil, errors.New("invalid request JSON"))
			return
		}
		if dec.Decode(new(any)) != io.EOF {
			send(400, nil, errors.New("expected one JSON request"))
			return
		}
		traceCtx := hostutil.WithInboundRequestID(r.Context(), r.Header.Get("X-Skill-CLI-Request-ID"))
		w.Header().Set("X-Skill-CLI-Request-ID", hostutil.RequestID(traceCtx))
		callCtx, cancel := context.WithTimeout(traceCtx, o.timeout)
		defer cancel()
		data, err := execute(callCtx, request)
		status := 200
		if err != nil {
			status = 422
		}
		send(status, data, err)
	})
	return mux
}
