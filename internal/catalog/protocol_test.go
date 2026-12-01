package catalog_test

import (
	"context"
	"github.com/getkin/kin-openapi/openapi3"
	"testing"
)

func TestPublishedGatewayProtocolIsValidOpenAPI(t *testing.T) {
	loader := openapi3.NewLoader()
	loader.IsExternalRefsAllowed = false
	doc, err := loader.LoadFromFile("../../docs/gateway-protocol.openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	if err = doc.Validate(context.Background()); err != nil {
		t.Fatal(err)
	}
}
