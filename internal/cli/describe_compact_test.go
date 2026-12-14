package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/wolvever/skill-cli/internal/capability"
)

func TestCompactDescribeOpenAPIContractAndLocations(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("SKILL_CLI_HOME", dir)
	spec := filepath.Join(dir, "pets.yaml")
	raw := `openapi: 3.0.3
info:
  title: Pets
  version: "1"
servers:
  - url: https://pets.example
paths:
  /pets/{petId}:
    put:
      operationId: updatePet
      summary: Update a pet
      parameters:
        - {name: petId, in: path, required: true, schema: {type: string}}
        - {name: summary, in: query, schema: {type: boolean}}
        - {name: X-Pet-Group, in: header, required: true, schema: {type: string}}
      requestBody:
        required: true
        content:
          application/json:
            schema:
              $ref: '#/components/schemas/Pet'
      security:
        - primary: []
        - primary: []
          secondary: []
        - {}
      responses:
        '200': { description: OK }
components:
  securitySchemes:
    primary: {type: http, scheme: bearer}
    secondary: {type: apiKey, in: header, name: X-Secondary}
  schemas:
    Pet:
      type: object
      required: [name]
      properties:
        name: {type: string}
        cat: {type: boolean}
        dog: {type: boolean}
      oneOf:
        - required: [cat]
        - required: [dog]
`
	if err := os.WriteFile(spec, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	registryRun(t, true, "import", spec)
	const id = "pets.updatePet"
	full := registryRun(t, true, "describe", id)
	if !strings.Contains(full, `"inputSchema"`) || strings.Contains(full, `"parameterLocations"`) {
		t.Fatal("full contract changed", full)
	}
	compact := registryRun(t, true, "describe", id, "--compact")
	var envelope struct {
		Data compactDescriptionResult `json:"data"`
	}
	if err := json.Unmarshal([]byte(compact), &envelope); err != nil {
		t.Fatalf("invalid output: %v", err)
	}
	got := envelope.Data
	if got.ID != id || got.Method != "PUT" || got.Path != "/pets/{petId}" || len(got.Inputs) != 4 || !got.FullSchemaRequired {
		t.Fatalf("invalid summary: %+v", got)
	}
	fields := map[string]compactInput{}
	for _, field := range got.Inputs {
		fields[field.Name] = field
	}
	path, header, query, body := fields["petId"], fields["X-Pet-Group"], fields["summary"], fields["body"]
	if path.In != "path" || !path.Required || header.In != "header" || !header.Required || query.In != "query" || query.Required ||
		body.In != "body" || !body.Required || !body.Conditional || !slices.Equal(body.RequiredFields, []string{"name"}) {
		t.Fatalf("wrong parameter projection: %+v", fields)
	}
	security := got.Security
	if security == nil || security.Alternatives != 3 || !security.Anonymous || len(security.SchemeGroups) != 2 ||
		!slices.Equal(security.SchemeGroups[1], []string{"primary", "secondary"}) {
		t.Fatalf("AND/OR security summary lost information: %+v", security)
	}
	if strings.Contains(compact, `"inputSchema"`) || strings.Contains(compact, `"requirements"`) {
		t.Fatal("compact rendered the full contract", compact)
	}
	registryRun(t, false, "describe", "pets", "--compact")
}

func TestCompactDescribeBoundsReturnedSchemaAndAuth(t *testing.T) {
	requirements := openapi3.SecurityRequirements{}
	properties := map[string]any{}
	for i := range 92 {
		requirements = append(requirements, openapi3.SecurityRequirement{"oauth2": []string{fmt.Sprintf("app:scope%d", i)}})
		properties[fmt.Sprintf("field%03d", i)] = map[string]any{"type": "string", "description": strings.Repeat("not in projection", 100)}
	}
	view := compactOperation(capability.Capability{
		ID: "hub.contact", Protocol: "openapi",
		Security:    &capability.OpenAPISecurity{Managed: true, Requirements: requirements},
		InputSchema: map[string]any{"type": "object", "properties": properties, "required": []string{"field091"}},
	})
	if len(view.Inputs) != compactFieldLimit || view.Inputs[0].Name != "field091" || !view.Inputs[0].Required || !view.FullSchemaRequired {
		t.Fatalf("missing limit or required field ordering: %+v", view)
	}
	if view.Security.Alternatives != 92 || !view.Security.Managed || len(view.Security.SchemeGroups) != 1 || !view.Security.ScopesOmitted {
		t.Fatalf("security projection was not compact: %+v", view.Security)
	}
	raw, err := json.Marshal(view)
	if err != nil || len(raw) > 4096 || strings.Contains(string(raw), "app:scope") {
		t.Fatalf("unbounded summary: %d bytes, %v", len(raw), err)
	}
}
