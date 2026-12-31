package openapi

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/pb33f/libopenapi"
	"github.com/pb33f/libopenapi/datamodel/high/base"
	v3high "github.com/pb33f/libopenapi/datamodel/high/v3"
	"github.com/pb33f/libopenapi/orderedmap"
	"github.com/valon-technologies/gestalt/server/core/catalog"
	"github.com/valon-technologies/gestalt/server/core/toolschema"
	"github.com/valon-technologies/gestalt/server/services/apps/declarative"
	"github.com/valon-technologies/gestalt/server/services/apps/operationexposure"
)

const maxSpecSize = 100 << 20 // 100 MB

var defaultClient = &http.Client{Timeout: 30 * time.Second}

func LoadDefinition(ctx context.Context, name, specURL string, allowedOps map[string]*operationexposure.OperationOverride) (*declarative.Definition, error) {
	body, err := fetch(ctx, specURL)
	if err != nil {
		return nil, fmt.Errorf("fetching %s: %w", specURL, err)
	}

	doc, err := libopenapi.NewDocument(body)
	if err != nil {
		return nil, fmt.Errorf("parsing %s: %w", specURL, err)
	}

	model, _ := doc.BuildV3Model()
	if model == nil {
		return nil, fmt.Errorf("could not build model for %s", specURL)
	}

	def := &declarative.Definition{Provider: name}

	if info := model.Model.Info; info != nil {
		def.DisplayName = info.Title
		def.Description = declarative.TruncateDescription(info.Description)
	}

	if len(model.Model.Servers) > 0 {
		serverURL := model.Model.Servers[0].URL
		if !strings.HasPrefix(serverURL, "http://") && !strings.HasPrefix(serverURL, "https://") {
			if base, err := url.Parse(specURL); err == nil {
				if ref, err := url.Parse(serverURL); err == nil {
					serverURL = base.ResolveReference(ref).String()
				}
			}
		}
		def.BaseURL = strings.TrimRight(serverURL, "/")
	}

	extractAuth(&model.Model, def)
	extractOperations(&model.Model, def, allowedOps)

	if len(def.Auth.Scopes) == 0 {
		def.Auth.Scopes = collectOperationScopes(&model.Model, allowedOps)
	}

	return def, nil
}

func fetch(ctx context.Context, specURL string) ([]byte, error) {
	if !strings.HasPrefix(specURL, "http://") && !strings.HasPrefix(specURL, "https://") {
		f, err := os.Open(strings.TrimPrefix(specURL, "file://"))
		if err != nil {
			return nil, err
		}
		defer func() { _ = f.Close() }()
		return io.ReadAll(io.LimitReader(f, maxSpecSize))
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, specURL, nil)
	if err != nil {
		return nil, err
	}

	resp, err := defaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d from %s", resp.StatusCode, specURL)
	}

	return io.ReadAll(io.LimitReader(resp.Body, maxSpecSize))
}

func extractScopes(scopes *orderedmap.Map[string, string]) []string {
	if scopes == nil {
		return nil
	}
	var result []string
	for pair := scopes.First(); pair != nil; pair = pair.Next() {
		result = append(result, pair.Key())
	}
	return result
}

func collectOperationScopes(model *v3high.Document, allowedOps map[string]*operationexposure.OperationOverride) []string {
	seen := make(map[string]struct{})
	collect := func(reqs []*base.SecurityRequirement) {
		for _, req := range reqs {
			if req.Requirements == nil {
				continue
			}
			for pair := req.Requirements.First(); pair != nil; pair = pair.Next() {
				for _, scope := range pair.Value() {
					seen[scope] = struct{}{}
				}
			}
		}
	}

	collect(model.Security)

	if model.Paths != nil && model.Paths.PathItems != nil {
		for pair := model.Paths.PathItems.First(); pair != nil; pair = pair.Next() {
			for _, op := range pair.Value().GetOperations().FromOldest() {
				if op.OperationId == "" {
					continue
				}
				if allowedOps != nil {
					if _, ok := allowedOps[op.OperationId]; !ok {
						continue
					}
				}
				collect(op.Security)
			}
		}
	}

	if len(seen) == 0 {
		return nil
	}
	result := make([]string, 0, len(seen))
	for scope := range seen {
		result = append(result, scope)
	}
	return result
}

func extractOperations(model *v3high.Document, def *declarative.Definition, allowedOps map[string]*operationexposure.OperationOverride) {
	def.Operations = make(map[string]declarative.OperationDef)

	if model.Paths == nil || model.Paths.PathItems == nil {
		return
	}

	for pair := model.Paths.PathItems.First(); pair != nil; pair = pair.Next() {
		path := pair.Key()
		pathItem := pair.Value()

		for method, op := range pathItem.GetOperations().FromOldest() {
			if op.OperationId == "" {
				continue
			}

			if allowedOps != nil {
				if _, ok := allowedOps[op.OperationId]; !ok {
					continue
				}
			}

			desc := op.Summary
			if desc == "" {
				desc = op.Description
			}
			opID := op.OperationId
			var allowedRoles []string
			var api *catalog.APIExposureMode
			var mcp *bool
			tags := catalog.MergeTags(op.Tags)
			if override := allowedOps[op.OperationId]; override != nil {
				if override.Description != "" {
					desc = override.Description
				}
				if override.Alias != "" {
					opID = override.Alias
				}
				allowedRoles = slices.Clone(override.AllowedRoles)
				tags = catalog.MergeTags(tags, override.Tags)
				api = override.API
				mcp = override.MCP
			}

			var (
				params       []declarative.ParameterDef
				paramNames   = toolschema.NewNameAllocator()
				seenRawNames = make(map[string]struct{})
			)
			for _, p := range op.Parameters {
				param := definitionParamFromOpenAPI(p, paramNames)
				seenRawNames[p.Name] = struct{}{}
				params = append(params, param)
			}

			requestContentType := ""
			if op.RequestBody != nil && op.RequestBody.Content != nil {
				for contentPair := op.RequestBody.Content.First(); contentPair != nil; contentPair = contentPair.Next() {
					mt := contentPair.Value()
					if mt.Schema == nil || mt.Schema.Schema() == nil {
						continue
					}
					schema := mt.Schema.Schema()
					if schema.Properties == nil {
						continue
					}
					requiredSet := make(map[string]bool, len(schema.Required))
					for _, r := range schema.Required {
						requiredSet[r] = true
					}
					for propPair := schema.Properties.First(); propPair != nil; propPair = propPair.Next() {
						rawName := propPair.Key()
						if _, exists := seenRawNames[rawName]; exists {
							continue
						}
						seenRawNames[rawName] = struct{}{}
						propSchema := propPair.Value().Schema()
						if propSchema == nil {
							continue
						}
						pType := "string"
						if len(propSchema.Type) > 0 {
							pType = propSchema.Type[0]
						}
						mapping := paramNames.Allocate(rawName)
						if contentPair.Key() == "multipart/form-data" && propSchema.Format == "binary" {
							pType = "object"
						}
						params = append(params, declarative.ParameterDef{
							Name:        mapping.Name,
							WireName:    mapping.WireName,
							Type:        pType,
							Location:    "body",
							Description: propSchema.Description,
							Required:    requiredSet[rawName],
						})
					}
					if contentPair.Key() == "multipart/form-data" {
						requestContentType = contentPair.Key()
					}
					break
				}
			}

			def.Operations[opID] = declarative.OperationDef{
				RequestContentType: requestContentType,

				Description:  desc,
				Method:       strings.ToUpper(method),
				Path:         path,
				AllowedRoles: allowedRoles,
				Tags:         tags,
				API:          api,
				MCP:          mcp,
				Parameters:   params,
			}
		}
	}
}

func definitionParamFromOpenAPI(p *v3high.Parameter, names *toolschema.NameAllocator) declarative.ParameterDef {
	paramType := "string"
	if p.Schema != nil && p.Schema.Schema() != nil {
		if types := p.Schema.Schema().Type; len(types) > 0 {
			paramType = types[0]
		}
	}
	mapping := names.Allocate(p.Name)
	return declarative.ParameterDef{
		Name:        mapping.Name,
		WireName:    mapping.WireName,
		Type:        paramType,
		Location:    p.In,
		Description: p.Description,
		Required:    p.Required != nil && *p.Required,
	}
}
