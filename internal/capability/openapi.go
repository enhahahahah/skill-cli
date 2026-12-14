package capability

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/getkin/kin-openapi/openapi3"
	"github.com/wolvever/skill-cli/internal/hostutil"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
)

type operation struct {
	method, path string
	op           *openapi3.Operation
	params       openapi3.Parameters
	serverURL    string
	routeErr     error
}
type openAPIProvider struct {
	cfg             ProviderConfig
	rawURL          string
	ops             map[string]operation
	limit           int64
	definitions     openapi3.Schemas
	securitySchemes openapi3.SecuritySchemes
	security        openapi3.SecurityRequirements
	jsonSchema2020  bool
	specDigest      string
}

func (r *Runtime) resolvedOpenAPIConfig(ctx context.Context, name string) (ProviderConfig, error) {
	provider, err := r.provider(ctx, name)
	if err != nil {
		return ProviderConfig{}, err
	}
	raw, release, err := providerLease(provider)
	if err != nil {
		return ProviderConfig{}, err
	}
	defer release()
	api, ok := raw.(*openAPIProvider)
	if !ok {
		return ProviderConfig{}, InvalidArgument("provider has no OpenAPI business address")
	}
	if api.rawURL == "" {
		return ProviderConfig{}, openAPIURLRequired()
	}
	return api.cfg, nil
}

func newOpenAPI(ctx context.Context, c ProviderConfig, limit int64) (provider Provider, resultErr error) {
	if err := validateExecutionPolicies(c); err != nil {
		return nil, err
	}
	var data []byte
	var err error
	ctx = hostutil.WithSourceAccess(ctx, c.sourceAccess)
	privateSpec := hostutil.HasSourceBinding(ctx, c.Spec)
	if c.CatalogSource != "" {
		sourceOrigin, _ := hostutil.SourceOrigin(c.CatalogSource)
		specOrigin, _ := hostutil.SourceOrigin(c.Spec)
		privateSpec = privateSpec && sourceOrigin == specOrigin
	}
	defer func() {
		if resultErr != nil && privateSpec {
			if code, _ := ErrorDetails(resultErr); code == "OPENAPI_URL_REQUIRED" {
				return
			}
			resultErr = NewFault("CONFIG_ERROR", "private API specification download or validation failed", "Check the source binding and specification; private response details are omitted.", nil)
		}
	}()
	if isHTTP(c.Spec) {
		data, err = hostutil.FetchSource(ctx, c.Spec, limit, c.CatalogSource)
	} else {
		f, e := os.Open(c.Spec)
		if e != nil {
			return nil, e
		}
		defer f.Close()
		data, err = readBounded(f, limit)
	}
	if err != nil {
		return nil, err
	}
	// External refs are disabled to avoid hidden filesystem/network reads. Internal $refs work.
	doc, err := loadOpenAPIDocument(ctx, data)
	if err != nil {
		if privateSpec {
			return nil, errors.New("private API specification validation failed; response details omitted")
		}
		return nil, err
	}
	if !strings.HasPrefix(doc.OpenAPI, "3.0.") && !strings.HasPrefix(doc.OpenAPI, "3.1.") && !strings.HasPrefix(doc.OpenAPI, "3.2.") {
		return nil, errors.New("only OpenAPI 3.0.x/3.1.x/3.2.x and normalized Swagger 2.0 JSON/YAML are supported")
	}
	if doc.JSONSchemaDialect != "" && doc.JSONSchemaDialect != "https://spec.openapis.org/oas/3.1/dialect/base" && doc.JSONSchemaDialect != "https://json-schema.org/draft/2020-12/schema" {
		return nil, errors.New("unsupported OpenAPI JSON Schema dialect")
	}
	rootURL := c.URL
	if rootURL == "" {
		rootURL = resolveOpenAPIServer(c, doc.Servers)
	} else if !validOpenAPIServer(rootURL) {
		return nil, NewFault("CONFIG_ERROR", "invalid OpenAPI business URL", "Use HTTP(S) without credentials, query or fragment.", nil)
	}
	p := &openAPIProvider{cfg: c, rawURL: rootURL, ops: map[string]operation{}, limit: limit, security: doc.Security, jsonSchema2020: strings.HasPrefix(doc.OpenAPI, "3.1.") || strings.HasPrefix(doc.OpenAPI, "3.2.")}
	p.cfg.URL = rootURL
	origin := openAPIServerOrigin(rootURL)
	if doc.Paths == nil && rootURL == "" {
		return nil, openAPIURLRequired()
	}
	if doc.Components != nil {
		p.definitions = doc.Components.Schemas
		p.securitySchemes = doc.Components.SecuritySchemes
	}
	if err := p.validateAuthSchemes(); err != nil {
		return nil, err
	}
	p.specDigest = fmt.Sprintf("%x", sha256.Sum256(data))
	if doc.Paths == nil {
		return p, nil
	}
	for path, item := range doc.Paths.Map() {
		for method, op := range item.Operations() {
			id := op.OperationID
			if id == "" {
				id = strings.ToLower(method) + ":" + path
			}
			if _, ok := p.ops[id]; ok {
				return nil, fmt.Errorf("duplicate operation ID: %s", id)
			}
			var operationServers openapi3.Servers
			if op.Servers != nil {
				operationServers = *op.Servers
			}
			serverURL, routeErr := openAPIOperationServer(c, rootURL, item.Servers, operationServers)
			serverOrigin := openAPIServerOrigin(serverURL)
			if routeErr != nil && rootURL == "" {
				return nil, routeErr
			}
			if routeErr == nil && origin == "" {
				// A rootless spec may provide business URLs at lower levels.
				// Pin their common origin without choosing an arbitrary raw base.
				origin, p.cfg.URL = serverOrigin, serverOrigin
			} else if routeErr == nil && serverOrigin != origin {
				routeErr = openAPIServerOriginMismatch()
				if rootURL == "" {
					return nil, routeErr
				}
			}
			// Operation-level parameters override path-level parameters by (in,name).
			params := openapi3.Parameters{}
			for _, v := range item.Parameters {
				if v.Value == nil {
					return nil, errors.New("unresolved parameter")
				}
				overridden := false
				for _, o := range op.Parameters {
					if o.Value != nil && o.Value.In == v.Value.In && o.Value.Name == v.Value.Name {
						overridden = true
					}
				}
				if !overridden {
					params = append(params, v)
				}
			}
			params = append(params, op.Parameters...)
			names := map[string]bool{}
			for _, param := range params {
				if param.Value == nil {
					return nil, errors.New("unresolved parameter")
				}
				name := param.Value.Name
				if names[name] || (name == "body" && op.RequestBody != nil) {
					return nil, fmt.Errorf("ambiguous argument name %q in operation %s", name, id)
				}
				names[name] = true
			}
			p.ops[id] = operation{method: method, path: path, op: op, params: params, serverURL: serverURL, routeErr: routeErr}
		}
	}
	if p.cfg.URL == "" {
		return nil, openAPIURLRequired()
	}
	for id, rule := range c.Execution {
		op, ok := p.ops[id]
		if !ok || rule.Poll == nil && !operationHasSSE(op) {
			return nil, executionConfigError()
		}
		if rule.Poll != nil {
			if err := p.checkPollTarget(rule.Poll); err != nil {
				return nil, err
			}
		}
	}
	return p, nil
}
func (p *openAPIProvider) Close() error { return nil }
func schemaFor(o operation, definitions openapi3.Schemas) map[string]any {
	props := map[string]any{}
	required := []string{}
	for _, param := range o.params {
		v := param.Value
		if v != nil {
			props[v.Name] = v.Schema
			if v.Required {
				required = append(required, v.Name)
			}
		}
	}
	if b := o.op.RequestBody; b != nil && b.Value != nil {
		media, kind := requestMedia(b.Value.Content)
		if media == nil {
			if alternatives := sortedUploadMedia(b.Value.Content); len(alternatives) == 1 {
				kind = alternatives[0]
				media = b.Value.Content[kind]
			}
		}
		if media != nil {
			props["body"] = schemaForUploadMedia(media, kind)
			if b.Value.Required {
				required = append(required, "body")
			}
		}
	}
	s := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		s["required"] = required
	}
	return bundleOpenAPISchema(s, definitions)
}

func bundleOpenAPISchema(schema any, definitions openapi3.Schemas) map[string]any {
	// Bundle only transitively referenced components so the described schema is
	// self-contained without loading unrelated API definitions into agent context.
	b, _ := json.Marshal(schema)
	var root map[string]any
	_ = json.Unmarshal(b, &root)
	defs := map[string]any{}
	var visit func(any)
	visit = func(value any) {
		switch v := value.(type) {
		case map[string]any:
			if ref, ok := v["$ref"].(string); ok && strings.HasPrefix(ref, "#/components/schemas/") {
				tail := strings.TrimPrefix(ref, "#/components/schemas/")
				name := strings.SplitN(tail, "/", 2)[0]
				key := strings.ReplaceAll(strings.ReplaceAll(name, "~1", "/"), "~0", "~")
				v["$ref"] = "#/$defs/" + tail
				if _, seen := defs[key]; !seen {
					defs[key] = nil
					if schema, found := definitions[key]; found {
						b, _ := json.Marshal(schema)
						var definition any
						_ = json.Unmarshal(b, &definition)
						defs[key] = definition
						visit(definition)
					}
				}
			}
			for _, child := range v {
				visit(child)
			}
		case []any:
			for _, child := range v {
				visit(child)
			}
		}
	}
	visit(root)
	if len(defs) > 0 {
		root["$defs"] = defs
	}
	return root
}
func (p *openAPIProvider) Discover(context.Context) ([]Capability, error) {
	out := []Capability{}
	for id, o := range p.ops {
		description := o.op.Summary
		if description == "" {
			description = o.op.Description
		}
		cap := Capability{ID: id, Description: description, Protocol: "openapi", Annotations: map[string]any{"method": o.method, "path": o.path, "readOnly": o.method == "GET" || o.method == "HEAD"}}
		if o.routeErr != nil {
			cap.UnavailableCode, _ = ErrorDetails(o.routeErr)
		}
		out = append(out, cap)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

type describeLocationsKey struct{}

// WithDescribeLocations requests argument locations for the compact CLI view.
func WithDescribeLocations(ctx context.Context) context.Context {
	return context.WithValue(ctx, describeLocationsKey{}, true)
}

func (p *openAPIProvider) Describe(ctx context.Context, id string) (Capability, error) {
	o, ok := p.ops[id]
	if !ok {
		return Capability{}, NewFault("NOT_FOUND", fmt.Sprintf("unknown operation %q", id), "List the provider to discover exact operation IDs.", ErrOperationNotFound)
	}
	description := o.op.Summary
	if o.op.Description != "" {
		if description != "" {
			description += "\n\n"
		}
		description += o.op.Description
	}
	annotations := map[string]any{"method": o.method, "path": o.path}
	if ctx.Value(describeLocationsKey{}) == true {
		locations := make(map[string]string, len(o.params)+1)
		for _, param := range o.params {
			locations[param.Value.Name] = param.Value.In
		}
		if o.op.RequestBody != nil {
			locations["body"] = "body"
		}
		annotations["parameterLocations"] = locations
	}
	upload := describeUpload(o, p.definitions, true)
	if len(upload) > 0 {
		annotations["requestBodyContractHash"] = "sha256:" + p.specDigest
	}
	if policy, managed := p.cfg.Execution[id]; managed {
		annotations["execution"] = "sse-artifact"
		if policy.Poll != nil {
			annotations["execution"] = "poll"
			// The contract also depends on the companion operation's binding.
			annotations["executionSpecHash"] = "sha256:" + p.specDigest
		}
	}
	result := Capability{ID: id, Description: description, Protocol: "openapi", InputSchema: schemaFor(o, p.definitions), Annotations: annotations}
	if o.routeErr != nil {
		result.UnavailableCode, _ = ErrorDetails(o.routeErr)
	}
	if requirements := p.authRequirements(o); requirements != nil || len(p.cfg.AuthBindings) > 0 {
		if requirements == nil {
			requirements = openapi3.SecurityRequirements{}
		}
		result.Security = &OpenAPISecurity{Requirements: requirements, Managed: len(p.cfg.AuthBindings) > 0}
	}
	if len(upload) > 0 {
		result.RequestBodyOptions = upload
	}
	result.ResponseStreams = describeResponseStreams(o, p.definitions)
	return result, nil
}
func scalar(v any) (string, error) {
	switch v.(type) {
	case string, bool, float64, int, int64, json.Number:
		return fmt.Sprint(v), nil
	default:
		return "", errors.New("only scalar path/query/header parameters are currently supported")
	}
}
func (p *openAPIProvider) Invoke(ctx context.Context, id string, args map[string]any) (result any, err error) {
	return p.invoke(ctx, id, args, false)
}
func (p *openAPIProvider) Validate(ctx context.Context, id string, args map[string]any) error {
	_, err := p.invoke(ctx, id, args, true)
	return err
}
func (p *openAPIProvider) invoke(ctx context.Context, id string, args map[string]any, dryRun bool) (any, error) {
	req, err := p.prepareRequest(ctx, id, args)
	if err != nil {
		return nil, err
	}
	if dryRun {
		return nil, nil
	}
	if policy, ok := p.cfg.Execution[id]; ok {
		return p.executePolicy(ctx, req, policy)
	}
	return executeHTTPRequest(req, p.cfg, p.limit)
}
func (p *openAPIProvider) prepareRequest(ctx context.Context, id string, args map[string]any) (result *http.Request, err error) {
	return p.prepareRequestWithUpload(ctx, id, args, nil, nil)
}

func (p *openAPIProvider) prepareRequestWithUpload(ctx context.Context, id string, args map[string]any, upload *uploadPreparedBody, fileParams map[string]bool) (result *http.Request, err error) {
	defer func() {
		if err != nil {
			var fault *Fault
			var network net.Error
			if !errors.As(err, &fault) && !errors.As(err, &network) && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
				err = NewFault("INVALID_ARGUMENT", err.Error(), "Describe the operation and correct its arguments.", err)
			}
		}
	}()
	o, ok := p.ops[id]
	if !ok {
		return nil, NewFault("NOT_FOUND", fmt.Sprintf("unknown operation %q", id), "List the provider to discover exact operation IDs.", ErrOperationNotFound)
	}
	if o.routeErr != nil {
		return nil, o.routeErr
	}
	requestConfig := p.cfg
	requestConfig.URL = o.serverURL
	if len(p.cfg.AuthBindings) > 0 {
		plan, err := p.authPlan(p.authRequirements(o))
		if err != nil {
			return nil, err
		}
		defer func() {
			if result != nil {
				result = withOpenAPIAuth(result, plan)
			}
		}()
	}
	path := o.path
	query := []string{}
	queryOwners := map[string]string{}
	known := map[string]bool{"body": true}
	// Per-call non-secret headers use the same request builder as configured headers.
	headers := map[string]string{}
	for _, param := range o.params {
		v := param.Value
		if v == nil {
			return nil, errors.New("unresolved parameter")
		}
		known[v.Name] = true
		value, exists := args[v.Name]
		if !exists {
			if v.Required {
				return nil, fmt.Errorf("missing required argument: %s", v.Name)
			}
			continue
		}
		if v.Schema != nil && v.Schema.Value != nil {
			if err := p.validateSchema(v.Schema.Value, value); err != nil {
				return nil, fmt.Errorf("invalid argument %s: %w", v.Name, err)
			}
		}
		serialized, err := serializeOpenAPIUploadParameter(v, value, fileParams[v.Name])
		if err != nil {
			return nil, err
		}
		switch v.In {
		case "path":
			path = strings.ReplaceAll(path, "{"+v.Name+"}", serialized)
		case "query":
			// Distinct parameters must not claim the same exploded query key.
			keys, err := url.ParseQuery(serialized)
			if err != nil {
				return nil, err
			}
			for key := range keys {
				if owner, exists := queryOwners[key]; exists && owner != v.Name {
					return nil, fmt.Errorf("query parameter collision: %s", key)
				}
				queryOwners[key] = v.Name
			}
			if serialized != "" {
				query = append(query, serialized)
			}
		case "header":
			headers[v.Name] = serialized
		}
	}
	for key := range args {
		if !known[key] {
			return nil, fmt.Errorf("unknown argument %q; run describe", key)
		}
	}
	var body json.RawMessage
	contentType := "application/json"
	if b := o.op.RequestBody; upload == nil && b != nil && b.Value != nil {
		value, exists := args["body"]
		if b.Value.Required && !exists {
			return nil, errors.New("missing required argument: body")
		}
		if exists {
			media, kind := requestMedia(b.Value.Content)
			if media == nil {
				return nil, errors.New("only application/json and inline multipart/form-data bodies are supported")
			}
			if media.Schema != nil && media.Schema.Value != nil {
				if err := p.validateSchema(media.Schema.Value, value); err != nil {
					return nil, fmt.Errorf("invalid body: %w", err)
				}
			}
			if kind == "multipart/form-data" {
				body, contentType, err = encodeMultipart(media, value, p.limit)
			} else {
				body, err = json.Marshal(value)
			}
			if err != nil {
				return nil, err
			}
		}
	} else if _, exists := args["body"]; exists && upload == nil {
		return nil, errors.New("operation has no request body")
	}
	if len(query) > 0 {
		path += "?" + strings.Join(query, "&")
	}
	if upload != nil {
		req, err := buildHTTPRequest(ctx, requestConfig, o.method, path, nil, headers, nil, p.limit)
		if err != nil {
			return nil, err
		}
		req.Body = http.NoBody
		if upload.Size > 0 {
			req.Body = io.NopCloser(upload.Reader)
		}
		req.ContentLength = upload.Size
		req.Header.Set("Content-Type", upload.ContentType)
		return req, nil
	}
	if contentType == "application/json" {
		return buildHTTPRequest(ctx, requestConfig, o.method, path, body, headers, nil, p.limit)
	}
	req, err := buildHTTPRequest(ctx, requestConfig, o.method, path, nil, headers, nil, p.limit)
	if err != nil {
		return nil, err
	}
	req.Body = io.NopCloser(bytes.NewReader(body))
	req.ContentLength = int64(len(body))
	req.Header.Set("Content-Type", contentType)
	return req, nil
}

// OpenAPI 3.1 uses JSON Schema 2020-12; the legacy VisitJSON mode intentionally
// ignores newer assertions. Keep the choice attached to the source document.
func (p *openAPIProvider) validateSchema(schema *openapi3.Schema, value any) error {
	var options []openapi3.SchemaValidationOption
	if p.jsonSchema2020 {
		options = append(options, openapi3.EnableJSONSchema2020())
	}
	if err := schema.VisitJSON(value, options...); err != nil {
		// Validation libraries can print the complete input, including secrets.
		return errors.New("value does not satisfy its OpenAPI schema; run describe")
	}
	return nil
}

func requestMedia(content openapi3.Content) (*openapi3.MediaType, string) {
	for _, kind := range []string{"application/json", "multipart/form-data"} {
		if media := content.Get(kind); media != nil {
			return media, kind
		}
	}
	return nil, ""
}

// Inline text parts only. Values never become filesystem paths and encoding
// overrides/files are rejected instead of guessing what bytes the agent meant.
func encodeMultipart(media *openapi3.MediaType, value any, limit int64) (json.RawMessage, string, error) {
	fields, ok := value.(map[string]any)
	if !ok {
		return nil, "", errors.New("multipart body must be a flat JSON object")
	}
	if len(media.Encoding) > 0 {
		return nil, "", errors.New("multipart encoding overrides are unsupported")
	}
	var buffer bytes.Buffer
	writer := multipart.NewWriter(&buffer)
	keys := make([]string, 0, len(fields))
	for key := range fields {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if strings.ContainsAny(key, "\r\n") {
			return nil, "", errors.New("multipart field name contains control characters")
		}
		if media.Schema != nil && media.Schema.Value != nil {
			if property := media.Schema.Value.Properties[key]; property != nil && property.Value != nil && property.Value.Format == "binary" {
				return nil, "", errors.New("multipart binary files are unsupported; use an explicit upload client")
			}
		}
		values, ok := fields[key].([]any)
		if !ok {
			values = []any{fields[key]}
		}
		for _, value := range values {
			text, err := scalar(value)
			if err != nil {
				return nil, "", errors.New("multipart values must be scalars or arrays of scalars")
			}
			if int64(buffer.Len()+len(text)) > limit {
				return nil, "", errors.New("multipart body exceeds max-bytes")
			}
			if err = writer.WriteField(key, text); err != nil {
				return nil, "", err
			}
			if int64(buffer.Len()) > limit {
				return nil, "", errors.New("multipart body exceeds max-bytes")
			}
		}
	}
	if err := writer.Close(); err != nil {
		return nil, "", err
	}
	if int64(buffer.Len()) > limit {
		return nil, "", errors.New("multipart body exceeds max-bytes")
	}
	return buffer.Bytes(), writer.FormDataContentType(), nil
}
