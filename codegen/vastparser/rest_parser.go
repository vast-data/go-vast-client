package vastparser

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"sort"
	"strings"

	"github.com/vast-data/go-vast-client/codegen/apibuilder"
	api "github.com/vast-data/go-vast-client/openapi_schema"
)

// RestResourceConfig represents a resource configuration parsed from untyped_rest.go
type RestResourceConfig struct {
	Name                  string                   // Type name (e.g., "Alarm")
	ResourcePath          string                   // API path (e.g., "alarms")
	Operations            string                   // CRUD string (e.g., "RUD")
	Pack                  string                   // OpenAPI pack: "vms", "dataengine", or "telemetry" (telemetry is DataEngine's second swagger; codegen treats it as dataengine)
	ExtraMethods          []apibuilder.ExtraMethod // Extra methods (manual +apiall: + auto-discovered)
	ExcludeMethods        []apibuilder.ExtraMethod // Exclusions from +apiexclude:extraMethod: annotations
	EmptyResponseMethods  []apibuilder.ExtraMethod // +apiall:emptyResponse: — allow empty typed *_Model
}

// RestParser parses rest/untyped_rest.go to extract resource configurations
type RestParser struct {
	resourceConfigs map[string]*RestResourceConfig // Key: resource type name
}

// NewRestParser creates a new RestParser
func NewRestParser() *RestParser {
	return &RestParser{
		resourceConfigs: make(map[string]*RestResourceConfig),
	}
}

// ParseRestFile parses a rest untyped file and extracts NewUntypedResource calls
// and field markers (+apiall / +apiexclude). OpenAPI pack is inferred from the
// file path: paths under rest/dataengine/ → PackDataEngine; otherwise PackVMS.
func (p *RestParser) ParseRestFile(filename string) error {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, filename, nil, parser.ParseComments)
	if err != nil {
		return fmt.Errorf("failed to parse %s: %w", filename, err)
	}

	pack := packForRestFile(filename)

	// First, parse field markers from UntypedVMSRest / UntypedRest struct
	p.parseFieldMarkers(file)

	// Then, walk the AST to find NewUntypedResource / newUntypedResource calls
	ast.Inspect(file, func(n ast.Node) bool {
		// Look for assignment statements like:
		// rest.Alarms = core.NewUntypedResource[untyped.Alarm](rest, "alarms", R, U, D)
		assignStmt, ok := n.(*ast.AssignStmt)
		if !ok {
			return true
		}

		// Check if RHS is a function call
		if len(assignStmt.Rhs) != 1 {
			return true
		}

		callExpr, ok := assignStmt.Rhs[0].(*ast.CallExpr)
		if !ok {
			return true
		}

		// Check if the function is NewUntypedResource with type parameters
		indexExpr, ok := callExpr.Fun.(*ast.IndexExpr)
		if !ok {
			// Try IndexListExpr for Go 1.18+ with multiple type parameters
			indexListExpr, ok := callExpr.Fun.(*ast.IndexListExpr)
			if !ok {
				return true
			}
			indexExpr = &ast.IndexExpr{
				X:     indexListExpr.X,
				Index: indexListExpr.Indices[0],
			}
		}

		if !isNewUntypedResourceCall(indexExpr.X) {
			return true
		}

		// Extract type parameter (e.g., untyped.Alarm)
		var typeName string
		switch typeArg := indexExpr.Index.(type) {
		case *ast.SelectorExpr:
			// untyped.Alarm -> "Alarm"
			typeName = typeArg.Sel.Name
		case *ast.Ident:
			// Just Alarm (unlikely but handle it)
			typeName = typeArg.Name
		default:
			return true
		}

		// Extract function arguments
		if len(callExpr.Args) < 2 {
			return true // Need at least rest and resourcePath
		}

		// Second argument is resource path (string literal)
		resourcePath := ""
		if lit, ok := callExpr.Args[1].(*ast.BasicLit); ok && lit.Kind == token.STRING {
			// Remove quotes from string literal
			resourcePath = strings.Trim(lit.Value, `"`)
		}

		// Remaining arguments are CRUD flags (C, R, U, D)
		var operations []string
		for i := 2; i < len(callExpr.Args); i++ {
			if ident, ok := callExpr.Args[i].(*ast.Ident); ok {
				operations = append(operations, ident.Name)
			}
		}

		// Convert CRUD flags to operations string
		opsString := strings.Join(operations, "")

		// Telemetry query resources live on the DataEngine rest facade but use
		// PackTelemetry (paths under telemetries/...).
		resourcePack := pack
		if pack == string(api.PackDataEngine) && isTelemetryResourcePath(resourcePath) {
			resourcePack = string(api.PackTelemetry)
		}

		// Check if config already exists (from field markers parsing)
		if existingConfig, exists := p.resourceConfigs[typeName]; exists {
			// Merge: keep ExtraMethods, update Name/ResourcePath/Operations/Pack
			existingConfig.Name = typeName
			existingConfig.ResourcePath = resourcePath
			existingConfig.Operations = opsString
			existingConfig.Pack = resourcePack
		} else {
			// Create new configuration
			p.resourceConfigs[typeName] = &RestResourceConfig{
				Name:         typeName,
				ResourcePath: resourcePath,
				Operations:   opsString,
				Pack:         resourcePack,
				ExtraMethods: []apibuilder.ExtraMethod{},
			}
		}

		return true
	})

	return nil
}

// packForRestFile returns the OpenAPI pack for a rest source file.
// Nested DataEngine rest lives under rest/dataengine/; everything else is VMS.
func packForRestFile(filename string) string {
	normalized := filepath.ToSlash(filename)
	if strings.Contains(normalized, "/dataengine/") {
		return string(api.PackDataEngine)
	}
	return string(api.PackVMS)
}

// isTelemetryResourcePath reports whether a DataEngine resource path belongs to
// the telemetries-query gateway segment (PackTelemetry).
func isTelemetryResourcePath(resourcePath string) bool {
	p := strings.Trim(resourcePath, "/")
	return p == "telemetries" || strings.HasPrefix(p, "telemetries/")
}

// isNewUntypedResourceCall reports whether expr is newUntypedResource or core.NewUntypedResource.
func isNewUntypedResourceCall(expr ast.Expr) bool {
	switch e := expr.(type) {
	case *ast.Ident:
		return e.Name == "newUntypedResource" || e.Name == "NewUntypedResource"
	case *ast.SelectorExpr:
		return e.Sel.Name == "NewUntypedResource" || e.Sel.Name == "newUntypedResource"
	default:
		return false
	}
}

// AutoDiscoverExtraMethods queries the embedded OpenAPI schema and, for each resource,
// automatically discovers all HTTP operations on paths that are not standard CRUD paths
// (i.e. not "/{collection}/" or "/{collection}/{id}/").
//
// Discovered methods are merged with any manually specified extra methods (from
// +apiall:extraMethod: annotations) and filtered against exclusions (from
// +apiexclude:extraMethod: annotations). Duplicates are silently discarded.
//
// Call this after ParseRestFile.
func (p *RestParser) AutoDiscoverExtraMethods() error {
	vmsPaths, err := api.GetAllPaths(api.PackVMS)
	if err != nil {
		return fmt.Errorf("failed to load VMS OpenAPI paths for extra-method auto-discovery: %w", err)
	}
	dePaths, err := api.GetAllPaths(api.PackDataEngine)
	if err != nil {
		return fmt.Errorf("failed to load DataEngine OpenAPI paths for extra-method auto-discovery: %w", err)
	}
	telemetryPaths, err := api.GetAllPaths(api.PackTelemetry)
	if err != nil {
		return fmt.Errorf("failed to load Telemetry OpenAPI paths for extra-method auto-discovery: %w", err)
	}

	for _, config := range p.resourceConfigs {
		if config.ResourcePath == "" {
			continue
		}

		allPaths := vmsPaths
		switch config.Pack {
		case string(api.PackDataEngine):
			allPaths = dePaths
		case string(api.PackTelemetry):
			allPaths = telemetryPaths
		}

		collectionPath := config.ResourcePath // e.g. "activedirectory" or "triggers/schedule"
		prefix := "/" + strings.Trim(collectionPath, "/") + "/"
		prefixNoSlash := "/" + strings.Trim(collectionPath, "/")

		// Build lookup sets for dedup and exclusion, using normalized paths.
		existingKeys := make(map[string]bool)
		for _, em := range config.ExtraMethods {
			existingKeys[em.Method+":"+normalizeAPIPath(em.Path)] = true
		}

		excludeKeys := make(map[string]bool)
		for _, em := range config.ExcludeMethods {
			excludeKeys[em.Method+":"+normalizeAPIPath(em.Path)] = true
		}

		var discovered []apibuilder.ExtraMethod

		for rawPath, methods := range allPaths {
			// Does this path belong to this resource?
			if rawPath != prefix && rawPath != prefixNoSlash &&
				!strings.HasPrefix(rawPath, prefix) {
				continue
			}

			// Skip standard CRUD paths (/collection/ and /collection/{id|guid}/).
			if isStandardCRUDPath(rawPath, collectionPath) {
				continue
			}

			normalizedP := normalizeAPIPath(rawPath)

			for _, method := range methods {
				key := method + ":" + normalizedP

				if existingKeys[key] {
					continue // already in manual list
				}
				if excludeKeys[key] {
					continue // explicitly excluded
				}

				discovered = append(discovered, apibuilder.ExtraMethod{
					Method: method,
					Path:   normalizedP,
				})
				// Prevent duplicates within this resource pass.
				existingKeys[key] = true
			}
		}

		// Sort for deterministic generation order.
		sort.Slice(discovered, func(i, j int) bool {
			pi, pj := discovered[i].Path, discovered[j].Path
			if pi != pj {
				return pi < pj
			}
			return discovered[i].Method < discovered[j].Method
		})

		config.ExtraMethods = append(config.ExtraMethods, discovered...)

		// Apply +apiall:emptyResponse: allowlist onto discovered/manual extra methods.
		emptyKeys := make(map[string]bool)
		for _, em := range config.EmptyResponseMethods {
			emptyKeys[em.Method+":"+normalizeAPIPath(em.Path)] = true
		}
		if len(emptyKeys) > 0 {
			for i := range config.ExtraMethods {
				key := config.ExtraMethods[i].Method + ":" + normalizeAPIPath(config.ExtraMethods[i].Path)
				if emptyKeys[key] {
					config.ExtraMethods[i].AllowEmptyResponse = true
				}
			}
		}
	}

	return nil
}

// isStandardCRUDPath returns true if the path is the standard collection list/create
// path or the standard single-resource path (with {id} or {guid} only).
// Other single params (e.g. {access_key}) are treated as extra methods.
// collectionPath may be nested (e.g. "triggers/schedule").
func isStandardCRUDPath(path, collectionPath string) bool {
	trimmed := strings.Trim(path, "/")
	col := strings.Trim(collectionPath, "/")
	if trimmed == col {
		return true
	}
	prefix := col + "/"
	if !strings.HasPrefix(trimmed, prefix) {
		return false
	}
	rest := strings.TrimPrefix(trimmed, prefix)
	return rest == "{id}" || rest == "{guid}"
}

// normalizeAPIPath ensures the path has a leading "/" and a trailing "/".
func normalizeAPIPath(path string) string {
	return "/" + strings.Trim(path, "/") + "/"
}

// GetResourceConfig returns the configuration for a given resource type name
func (p *RestParser) GetResourceConfig(resourceName string) (*RestResourceConfig, bool) {
	config, exists := p.resourceConfigs[resourceName]
	return config, exists
}

// GetAllConfigs returns all parsed resource configurations
func (p *RestParser) GetAllConfigs() map[string]*RestResourceConfig {
	return p.resourceConfigs
}

// parseFieldMarkers parses field comments from the UntypedVMSRest struct
func (p *RestParser) parseFieldMarkers(file *ast.File) {
	ast.Inspect(file, func(n ast.Node) bool {
		// Look for struct declarations that carry resource field markers.
		typeSpec, ok := n.(*ast.TypeSpec)
		if !ok || (typeSpec.Name.Name != "UntypedVMSRest" && typeSpec.Name.Name != "UntypedRest") {
			return true
		}

		structType, ok := typeSpec.Type.(*ast.StructType)
		if !ok {
			return true
		}

		// Iterate through fields
		for _, field := range structType.Fields.List {
			if field.Doc == nil || len(field.Names) == 0 {
				continue
			}

			fieldName := field.Names[0].Name

			// Skip internal fields (lowercase or starting with dummy)
			if fieldName == "ctx" || fieldName == "Session" || fieldName == "resourceMap" || fieldName == "dummy" {
				continue
			}

			// Extract the actual type name from field.Type (e.g., "*untyped.SupportBundles" -> "SupportBundles")
			typeName := p.extractTypeName(field.Type)
			if typeName == "" {
				continue
			}

			// Parse markers from field comments
			for _, comment := range field.Doc.List {
				text := strings.TrimSpace(strings.TrimPrefix(comment.Text, "//"))

				// +apiall:extraMethod:METHOD=/path/  – manually specified extra method
				if strings.HasPrefix(text, "+apiall:extraMethod:") {
					marker := strings.TrimPrefix(text, "+apiall:extraMethod:")
					parts := strings.SplitN(marker, "=", 2)
					if len(parts) != 2 {
						continue
					}
					methodsStr := parts[0]
					path := parts[1]
					methods := strings.Split(methodsStr, "|")
					config := p.findOrCreateConfigByTypeName(typeName)
					for _, method := range methods {
						method = strings.TrimSpace(method)
						if method != "" {
							config.ExtraMethods = append(config.ExtraMethods, apibuilder.ExtraMethod{
								Method: method,
								Path:   path,
							})
						}
					}
				}

				// +apiexclude:extraMethod:METHOD=/path/  – opt specific method out of auto-discovery
				if strings.HasPrefix(text, "+apiexclude:extraMethod:") {
					marker := strings.TrimPrefix(text, "+apiexclude:extraMethod:")
					parts := strings.SplitN(marker, "=", 2)
					if len(parts) != 2 {
						continue
					}
					methodsStr := parts[0]
					path := parts[1]
					methods := strings.Split(methodsStr, "|")
					config := p.findOrCreateConfigByTypeName(typeName)
					for _, method := range methods {
						method = strings.TrimSpace(method)
						if method != "" {
							config.ExcludeMethods = append(config.ExcludeMethods, apibuilder.ExtraMethod{
								Method: method,
								Path:   path,
							})
						}
					}
				}

				// +apiall:emptyResponse:METHOD=/path/  – allow typed empty *_Model when OpenAPI
				// response schema is missing or an empty object (e.g. real 200 with empty body).
				// Empty typed models are NEVER inferred from status codes alone — annotation required.
				if strings.HasPrefix(text, "+apiall:emptyResponse:") {
					marker := strings.TrimPrefix(text, "+apiall:emptyResponse:")
					parts := strings.SplitN(marker, "=", 2)
					if len(parts) != 2 {
						continue
					}
					methodsStr := parts[0]
					path := parts[1]
					methods := strings.Split(methodsStr, "|")
					config := p.findOrCreateConfigByTypeName(typeName)
					for _, method := range methods {
						method = strings.TrimSpace(method)
						if method != "" {
							config.EmptyResponseMethods = append(config.EmptyResponseMethods, apibuilder.ExtraMethod{
								Method:             method,
								Path:               path,
								AllowEmptyResponse: true,
							})
						}
					}
				}
			}
		}

		return false // Found the struct, no need to continue
	})
}

// extractTypeName extracts the type name from a field's type expression
// e.g., "*untyped.SupportBundles" -> "SupportBundles"
func (p *RestParser) extractTypeName(typeExpr ast.Expr) string {
	// Handle pointer types: *untyped.SupportBundles
	if starExpr, ok := typeExpr.(*ast.StarExpr); ok {
		typeExpr = starExpr.X
	}

	// Handle selector expressions: untyped.SupportBundles
	if selExpr, ok := typeExpr.(*ast.SelectorExpr); ok {
		return selExpr.Sel.Name
	}

	// Handle simple identifiers: SupportBundles (if no package qualifier)
	if ident, ok := typeExpr.(*ast.Ident); ok {
		return ident.Name
	}

	return ""
}

// findOrCreateConfigByTypeName finds or creates a config entry by type name
func (p *RestParser) findOrCreateConfigByTypeName(typeName string) *RestResourceConfig {
	// Check if config already exists
	if config, exists := p.resourceConfigs[typeName]; exists {
		return config
	}

	// Create new config (will be filled in by newUntypedResource parsing)
	config := &RestResourceConfig{
		Name:         typeName,
		ExtraMethods: []apibuilder.ExtraMethod{},
	}
	p.resourceConfigs[typeName] = config
	return config
}

// ConvertToOperations converts a RestResourceConfig to apibuilder.Operations
func (config *RestResourceConfig) ConvertToOperations() *apibuilder.Operations {
	if config == nil {
		return nil
	}

	return &apibuilder.Operations{
		Operations: strings.ToUpper(config.Operations),
		URL:        config.ResourcePath,
	}
}
