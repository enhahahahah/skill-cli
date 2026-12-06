package capability

import (
	"context"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"strings"

	"github.com/getkin/kin-openapi/openapi2"
	"github.com/getkin/kin-openapi/openapi2conv"
	"github.com/getkin/kin-openapi/openapi3"
	"go.yaml.in/yaml/v4"
)

// Swagger is input normalization only: the resulting document uses the same
// schema checks, destination pinning, header rules and dry-run path as OAS3.
func loadOpenAPIDocument(ctx context.Context, data []byte) (*openapi3.T, error) {
	var version struct {
		Swagger string `yaml:"swagger"`
		OpenAPI string `yaml:"openapi"`
	}
	if err := yaml.Unmarshal(data, &version); err != nil {
		return nil, fmt.Errorf("invalid API specification: %w", err)
	}
	loader := openapi3.NewLoader()
	loader.Context = ctx
	loader.IsExternalRefsAllowed = false
	if version.Swagger == "" {
		return loader.LoadFromData(data)
	}
	if version.Swagger != "2.0" || version.OpenAPI != "" {
		return nil, fmt.Errorf("only Swagger 2.0 or OpenAPI 3.0/3.1/3.2 specifications are supported")
	}
	var doc openapi2.T
	if err := openapi2.UnmarshalFromData(data, &doc); err != nil {
		return nil, err
	}
	normalize := func(params openapi2.Parameters) error {
		for _, p := range params {
			if p == nil {
				return fmt.Errorf("invalid Swagger parameter")
			}
			if p.Type.Is("file") && p.In != "formData" {
				return fmt.Errorf("Swagger file parameters require formData")
			}
			if !p.Type.Is("array") {
				continue
			}
			if p.CollectionFormat == "" {
				p.CollectionFormat = "csv"
			}
			switch p.CollectionFormat {
			case "csv":
			case "ssv", "pipes", "multi":
				if p.In != "query" && p.In != "formData" {
					return fmt.Errorf("Swagger collectionFormat %s requires query or formData parameters", p.CollectionFormat)
				}
			default:
				return fmt.Errorf("unsupported Swagger collectionFormat %s", p.CollectionFormat)
			}
		}
		return nil
	}
	// Referenced global parameters are normalized before conversion too.
	globals := openapi2.Parameters{}
	for _, p := range doc.Parameters {
		globals = append(globals, p)
	}
	if err := normalize(globals); err != nil {
		return nil, err
	}
	for _, path := range doc.Paths {
		if path == nil {
			return nil, fmt.Errorf("invalid Swagger path")
		}
		if err := normalize(path.Parameters); err != nil {
			return nil, err
		}
		for _, op := range path.Operations() {
			if err := normalize(op.Parameters); err != nil {
				return nil, err
			}
		}
	}
	formats, err := prepareSwaggerForms(&doc)
	if err != nil {
		return nil, err
	}
	converted, err := openapi2conv.ToV3WithLoader(&doc, loader, nil)
	if err != nil {
		return nil, err
	}
	for _, form := range formats {
		path := converted.Paths.Value(form.path)
		if path == nil {
			return nil, fmt.Errorf("failed to normalize Swagger formData path")
		}
		op := path.GetOperation(form.method)
		if op == nil || op.RequestBody == nil || op.RequestBody.Value == nil {
			return nil, fmt.Errorf("failed to normalize Swagger formData body")
		}
		body := op.RequestBody.Value
		body.Required = form.required
		for _, m := range body.Content {
			for name, encoding := range form.encodings {
				m.WithEncoding(name, encoding)
			}
		}
	}
	return converted, nil
}

type swaggerForm struct {
	path, method string
	required     bool
	encodings    openapi3.Encodings
}

func prepareSwaggerForms(doc *openapi2.T) ([]swaggerForm, error) {
	var forms []swaggerForm
	for path, item := range doc.Paths {
		for method, operation := range item.Operations() {
			fields := map[string]*openapi2.Parameter{}
			for _, params := range []openapi2.Parameters{item.Parameters, operation.Parameters} {
				for _, p := range params {
					p = swaggerParameter(p, doc.Parameters)
					if p != nil && p.In == "formData" {
						fields[p.Name] = p
					}
				}
			}
			if len(fields) == 0 {
				continue
			}
			if method == http.MethodGet || method == http.MethodHead {
				return nil, fmt.Errorf("Swagger formData is unsupported on %s requests", method)
			}
			form := swaggerForm{path: path, method: method, encodings: openapi3.Encodings{}}
			hasFile := false
			for name, field := range fields {
				hasFile = hasFile || field.Type.Is("file")
				form.required = form.required || field.Required
				if field.Type.Is("array") {
					style, explode := "form", false
					switch field.CollectionFormat {
					case "multi":
						explode = true
					case "pipes":
						style = "pipeDelimited"
					case "ssv":
						style = "spaceDelimited"
					}
					form.encodings[name] = &openapi3.Encoding{Style: style, Explode: &explode, ContentType: "text/plain"}
				}
			}
			consumes := operation.Consumes
			if len(consumes) == 0 {
				consumes = doc.Consumes
			}
			if len(consumes) == 0 {
				consumes = []string{"application/x-www-form-urlencoded"}
				if hasFile {
					consumes[0] = "multipart/form-data"
				}
				operation.Consumes = consumes
			}
			for _, contentType := range consumes {
				base, _, err := mime.ParseMediaType(contentType)
				if err != nil || (base != "multipart/form-data" && (hasFile || base != "application/x-www-form-urlencoded")) {
					return nil, fmt.Errorf("Swagger formData consumes must select a form media type; file parameters require multipart/form-data")
				}
			}
			forms = append(forms, form)
		}
	}
	return forms, nil
}

func swaggerParameter(p *openapi2.Parameter, globals map[string]*openapi2.Parameter) *openapi2.Parameter {
	const prefix = "#/parameters/"
	if p == nil || p.Ref == "" {
		return p
	}
	// Follow only local parameter references. The OpenAPI loader separately
	// rejects external references and reports unresolved references.
	for range len(globals) + 1 {
		if p == nil || p.Ref == "" {
			return p
		}
		if !strings.HasPrefix(p.Ref, prefix) {
			return nil
		}
		key, err := url.PathUnescape(strings.TrimPrefix(p.Ref, prefix))
		if err != nil {
			return nil
		}
		key = strings.NewReplacer("~1", "/", "~0", "~").Replace(key)
		p = globals[key]
	}
	return nil
}
