# Code Generation

This directory contains the code generation tools for the VAST Data Go Client.

## Available Markers

### Basic Resource Markers

- `+apityped:details:GET=<path>` - Generates `SearchParams` and `DetailsModel` for typed resources
- `+apityped:upsert:POST=<path>` - Generates `RequestBody` and `UpsertModel` for typed resources
- `+apityped:upsert:PUT=<path>` - Same as POST but for PUT operations
- `+apityped:upsert:PATCH=<path>` - Same as POST but for PATCH operations

### Extra Methods (auto-discovered)

Non-CRUD paths under each resource collection are **auto-discovered** from the
embedded OpenAPI schema. Manual `+apiall:extraMethod:` / `+apityped:extraMethod:` /
`+apiuntyped:extraMethod:` annotations are obsolete and should not be added.

Optional markers on fields in `rest/untyped_rest.go` (or DataEngine rest files):

```go
// Skip a discovered path
// +apiexclude:extraMethod:GET|PATCH|DELETE=/config/{key}/

// Allow an empty typed *_Model when OpenAPI has no/empty response schema
// +apiall:emptyResponse:PATCH=/views/{id}/legal_hold/
```

## Running Code Generation

```bash
# Generate all resources (typed + untyped)
make autogen

# Or individually:
make generate-typed    # Generate typed resources only
make generate-untyped  # Generate untyped resources only
```

## OpenAPI packs (VMS + DataEngine + Telemetry)

All archives live under one subfolder and are loaded via `embed.FS`:

| Pack | Archive (`embed.FS` path) | Source | Make target |
|------|---------------------------|--------|-------------|
| VMS | `packs/api.tar.gz` | Swagger 2.0 → convert to OAS3 | `make gen-openapi-tar <swagger.yaml>` |
| DataEngine | `packs/dataengine.tar.gz` | OpenAPI 3.x as-is (skip conversion) | `make gen-openapi-tar-dataengine <openapi3.yaml>` |
| Telemetry | `packs/telemetry.tar.gz` | OpenAPI 3.x + `--path-prefix telemetries` | `make gen-openapi-tar-telemetry <openapi3.yaml>` |

```bash
# VMS — path is required
make gen-openapi-tar /path/to/vms_swagger.yaml

# DataEngine / serverless — path is required (no default location)
make gen-openapi-tar-dataengine /path/to/provisioning.yaml
make gen-openapi-tar-dataengine /path/to/provisioning.yaml --debug

# DataEngine telemetries-query (same rest facade; paths prefixed /telemetries)
make gen-openapi-tar-telemetry /path/to/telemetries_query.yaml
```

Obtain the YAML from a DataEngine-enabled export or from an `orion/serverless` checkout
(`api/spec/provisioning.yaml`, `api/spec/telemetries_query.yaml`). There is **no** hardcoded path inside this repo.

OpenAPI 3.x inputs are detected automatically (`openapi: 3.x`); swagger2→v3 conversion is skipped.
External `$ref`s (e.g. `common.yaml`) are internalized into the pack so the embed is self-contained.
Telemetry packing rewrites paths with `--path-prefix telemetries` so resource paths align with the
VMS gateway (`/api/{version}/serverless/telemetries/...`).

Runtime:

- `openapi_schema.FS` (`embed.FS` of `packs/*.tar.gz`) + `PackVMS` / `PackDataEngine` / `PackTelemetry`
- `GetAllPaths(Pack…)`, `GetOpenApiResource(Pack…)`, …
- Facades: nested rest `rest/dataengine` → `vms.DataEngine.*` (telemetry is on the same rest, not a sub-rest)
- URL shape: `/api/{version}/serverless/{resource}/` (`apiRoot = "serverless"`; VMS rest uses empty `apiRoot`)
- Telemetry URL shape: `/api/{version}/serverless/telemetries/{resource}/`
- Untyped resources: `resources/untyped/dataengine`
- Typed resources: `resources/typed/dataengine` (`make generate-typed PACK=dataengine` regenerates provisioning + telemetries-query together)
- Pack for codegen is inferred from the rest file path (`rest/dataengine/` → DataEngine); resource paths under `telemetries/` still resolve schemas via `PackTelemetry` at runtime
- Use `PACK=vms|dataengine|all` with `make generate-typed` so VMS outputs are not rewritten when only DataEngine changed

## SearchParams and RawData

All generated `SearchParams` structs include a special `RawData` field:

```go
type UserSearchParams struct {
    Name string `json:"name,omitempty"`
    Uid  int64  `json:"uid,omitempty"`
    // ... other fields ...
    
    // RawData allows arbitrary search parameters as key/value pairs.
    // Use this when you need fuzzy search or parameters not covered by typed fields.
    // For example: path__contains, name__icontains, etc.
    // This field is excluded from JSON/YAML serialization.
    RawData core.Params `json:"-" yaml:"-"`
}
```

**Usage:**
```go
// Option 1: Use typed fields
params := &UserSearchParams{Name: "john"}

// Option 2: Use RawData for fuzzy search
params := &UserSearchParams{
    RawData: core.Params{
        "name__contains": "john",
        "path__contains": "/foo",
    },
}
```

## Simplified Body Parameters (Untyped Extra Methods)

For untyped extra methods with request bodies containing 1-3 simple fields, the generator automatically creates type-safe inline parameters instead of requiring a generic `core.Params` map.

### Requirements for Simplification

A request body is simplified when ALL conditions are met:
- The body has 1-3 properties
- All properties are simple types (`string`, `int`, `int64`, `float64`, `bool`)
- No complex nested objects or arrays

### Example

**OpenAPI DELETE with single field:**
```yaml
delete:
  parameters:
  - in: body
    schema:
      type: object
      properties:
        access_key:
          type: string
      required:
      - access_key
```

**Generated (Simplified):**
```go
func (u *UserKey) UserKeyDeleteAccessKeys(id any, accessKey string) error {
    // Body automatically constructed: {"access_key": accessKey}
}
```

**Generated (4+ fields - not simplified):**
```go
func (r *Resource) MethodName(id any, body core.Params) (core.Record, error) {
    // User constructs body manually
}
```

### Benefits

- **Type Safety**: Compile-time checking
- **Better IDE Support**: Autocomplete and documentation
- **Cleaner API**: `DeleteAccessKeys(id, "key123")` vs `DeleteAccessKeys(id, core.Params{"access_key": "key123"})`

**Parameter Naming**: `access_key` → `accessKey`, `tenant_id` → `tenantId`

## Model Generation

The code generator creates two types of models:

1. **DetailsModel** - Used for GET/List responses (read-only view)
2. **UpsertModel** - Used for POST/PUT/PATCH responses (after create/update)

These are often different because creation/update operations may return additional fields (e.g., generated tokens, IDs) that aren't part of the standard detail view.

## Deprecation Notice

The following markers are deprecated but still supported for backward compatibility:
- `+apityped:searchQuery:GET` → Use `+apityped:details:GET`
- `+apityped:createQuery:POST` → Use `+apityped:upsert:POST`
- `+apityped:detailsQuery:GET` → Use `+apityped:details:GET`
- `+apityped:upsertQuery:POST` → Use `+apityped:upsert:POST`
- `+apityped:requestBody:POST` → Use `+apityped:upsert:POST`
- `+apityped:model:SCHEMA` → **Not supported**, use details/upsert markers instead

