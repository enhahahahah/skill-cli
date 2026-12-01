package capability

import (
	"context"
	"fmt"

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
		return nil, fmt.Errorf("only Swagger 2.0 or OpenAPI 3.0/3.1 specifications are supported")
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
			if p.In == "formData" {
				return fmt.Errorf("Swagger formData parameters are unsupported; use an OpenAPI multipart definition")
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
				if p.In != "query" {
					return fmt.Errorf("Swagger collectionFormat %s requires query parameters", p.CollectionFormat)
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
	return openapi2conv.ToV3WithLoader(&doc, loader, nil)
}
