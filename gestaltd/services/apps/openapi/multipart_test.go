package openapi

import (
	"context"
	"testing"

	"github.com/valon-technologies/gestalt/server/core/catalog"
	"github.com/valon-technologies/gestalt/server/services/apps/declarative"
	"gopkg.in/yaml.v3"
)

func TestLoadMultipartOperation(t *testing.T) {
	srv := serveYAML(t, `openapi: 3.0.3
info:
  title: Uploads
  version: "1"
servers:
  - url: https://api.example.com
paths:
  /uploads/{id}/send:
    post:
      operationId: uploads.send
      parameters:
        - name: id
          in: path
          required: true
          schema:
            type: string
      requestBody:
        required: true
        content:
          multipart/form-data:
            schema:
              type: object
              required: [file]
              properties:
                file:
                  type: string
                  format: binary
                part_number:
                  type: string
      responses:
        '200':
          description: Uploaded
`)
	t.Cleanup(srv.Close)
	def, err := LoadDefinition(context.Background(), "uploads", srv.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	cat := declarative.CatalogFromDefinition(def)
	data, err := yaml.Marshal(cat)
	if err != nil {
		t.Fatal(err)
	}
	var restored catalog.Catalog
	if err := yaml.Unmarshal(data, &restored); err != nil {
		t.Fatal(err)
	}
	op, ok := catalog.OperationByID(restored.Clone(), "uploads.send")
	if !ok || op.RequestContentType != "multipart/form-data" {
		t.Fatalf("lost multipart transport metadata: %#v", op)
	}
	if len(op.Parameters) != 3 || op.Parameters[1].Name != "file" || op.Parameters[1].Type != "object" || !op.Parameters[1].Required {
		t.Fatalf("invalid binary parameter: %#v", op.Parameters)
	}
}
