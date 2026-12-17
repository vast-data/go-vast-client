# Changelog

All notable changes to this project will be documented in this file.

## 0.171.0

BREAKING CHANGES:

* **TLS Certificate Verification On by Default**: `VMSConfig.SslVerify` changed from `bool` (default `false`, verification OFF) to `*bool`, where `nil` (unset) means verify. 

ENHANCEMENTS:

* **Custom CA and mTLS Client Certificates**: Added `VMSConfig.TLS` (`TLSConfig`) to trust a custom CA for the VMS server certificate and to present a client certificate when VMS requires mTLS (`PATCH /vms/{id}/set_client_certificate/`). Each item is given as a file path or as PEM material. Client certificate files are re-read on each new TLS connection, so rotated certificates are used without recreating the client.
* **TLSOpts Hook**: Added `VMSConfig.TLSOpts []func(*tls.Config)` to adjust the generated TLS config (cipher suites, min version, ...).

## 0.170.0

ENHANCEMENTS:

* **DataEngine Telemetry OpenAPI Pack (`PackTelemetry`)**: Added `openapi_schema.PackTelemetry` (`openapi_schema/packs/telemetry.tar.gz`) and consolidated all embedded OpenAPI packs under `openapi_schema/packs/*.tar.gz` (`api.tar.gz`, `dataengine.tar.gz`, `telemetry.tar.gz`). Added `make gen-openapi-tar-telemetry` and `--path-prefix` support in `codegen/misc/convert_swagger.py` / `pack_oas3.go`.
* **DataEngine Telemetry Resources**: Added untyped and typed resources `Telemetry`, `Traces`, `Logs`, and `Metrics` on `rest/dataengine` (`rest.DataEngine.{Telemetry,Traces,Logs,Metrics}`), along with generated telemetry models (`resources/typed/dataengine/{telemetry,trace,log,metric}_autogen.go` and `telemetry_components.go`).
* **Raw OpenAPI Response Schema Lookup**: Added `openapi_schema.GetRawResponseModelSchema` to inspect full wire response schemas without unwrapping pagination envelopes, and scoped DRF `"results"` unwrapping to `PackVMS` so non-VMS responses with a `"results"` field (such as `/telemetries/metrics`) are not unwrapped.
* **Cycle-Safe Typed Codegen**: Added recursive schema cycle breaking (`BeginType` / `PreferComponentRefs`) in `codegen/cmd/generate-typed-resources` to support self-referential telemetry component schemas (`SpansTree`).

## 0.169.0

BUG FIXES:

* **KeyLocker Mutual Exclusion**: `KeyLocker.Lock` could hand the same key to two goroutines at once when an unlock deleted the map entry while another caller had already loaded it. The lookup and the reference count now update under one mutex.
* **Wrapped ApiError Panic**: `IgnoreStatusCodes` and `ExpectStatusCodes` (and the internal retry/auth/hint paths) used a direct `err.(*ApiError)` assertion after `IsApiError`, which uses `errors.As`. A wrapped API error, such as the one `WaitAPICondition` returns, caused a panic. They now use `errors.As` throughout.

## 0.168.0

BREAKING CHANGES:

* **BlockHostMapping / Delta Resource Paths**: Untyped resource paths now match OpenAPI — `blockmappings` (was `blockhostvolumes`) and `delta` (was `deltas`). LIST/READ URLs change accordingly; bulk/config extras are discovered again.
* **TopicTopics_GET Removed**: Collection `GET /topics/` is covered by `List` / `ListWithContext`. Untyped `TopicTopics_POST` / `TopicTopics_PATCH` remain as extras.
* **PartialUserQuota.IsGroup**: Removed from `Component_PartialUserQuota` after the OpenAPI schema drop. `Component_UserQuota.IsGroup` remains.

BUG FIXES:

* **JWT Reuse Window**: After a successful authorize, callers that arrive within a short window (default 30s) reuse that token instead of renewing again. Covers late 401s for a token a peer has already replaced, not only waiters of an in-flight authorize.

## 0.167.0

ENHANCEMENTS:

* **Transient poll retries**: While waiting on async tasks, temporary network / availability errors (connection reset, EOF, 502/503/504, unreachable) are retried until the wait timeout. Configurable via `WaitAPIConditionConfig.TransientInterval` (default 5s).

## 0.166.0

ENHANCEMENTS:

* **Typed View Legal Hold PATCH**: Added `ViewLegalHold_PATCH` with an empty `ViewLegalHold_PATCH_Model` for the empty OpenAPI response body (TERF-297).
* **Typed View S3 CORS POST**: Added typed request/response models for `ViewS3corsConfiguration_POST`, including nested CORS rule item types (TERF-297).
* **View S3 CORS POST Response Shape**: Untyped `ViewS3corsConfiguration_POST` / `ViewS3corsConfigurationWithContext_POST` now return `core.Record` (`{"cors_rules": [...]}`) instead of `core.RecordSet`, matching the live OpenAPI response (TERF-297).
* **Codegen Empty Responses**: `+apiall:emptyResponse:` opts in to generating empty typed `*_Model` structs when OpenAPI omits a response schema. Obsolete manual `+apiall:extraMethod:` annotations were dropped where methods are auto-discovered from the schema.

## 0.165.0

ENHANCEMENTS:

* **HTTPClient Accessor**: `core.VMSSession.HTTPClient()` and `HTTPClient()` on `UntypedVMSRest` / `TypedVMSRest` return the `*http.Client` behind every API request, so callers can wrap its `Transport` with tracing or metrics middleware. JWT login/refresh use a separate client and are not affected.

## 0.164.0

BREAKING CHANGES:

* **VmsNetworkSettings GET Envelope**: Regenerated from updated VMS OpenAPI. `VmsNetworkSettings_GET_Model` now matches the live `{"data": {...}}` response — fields such as `ManagementVips`, `ExternalGateways`, and `Dns` live under `settings.Data` instead of the top-level struct (ORION-428767). Update call sites accordingly.

## 0.163.0

ENHANCEMENTS:

* **Expanded DataEngine API Coverage**: Added typed and untyped resources for agents, agent deployments, services, service deployments, stacks, gateways, JWT providers, topics, generic triggers, pipeline revisions, reports, dashboard statistics, and search.

## 0.162.0

BREAKING CHANGES:

* **AfterRequestFn Status Code**: `VMSConfig.AfterRequestFn` is now `func(ctx context.Context, response Renderable, statusCode int) (Renderable, error)`. The hook runs for every attempt — 2xx, non-2xx (e.g. 503), and transport failures (`statusCode` 0). On failure `response` is `nil` (not an empty `Record{}`); empty `Record{}` still means a successful empty body. Update any custom after-request hooks accordingly.

## 0.161.0

ENHANCEMENTS:

* **Exists Sparse Fields**: `Exists` / `ExistsWithContext` request `?fields=id` or `?fields=guid` when the OpenAPI collection has an item path (`/{id}` or `/{guid}`). Identity-less resources omit `fields`. Caller-supplied `fields` are preserved.
* **Create/Update/Ensure/Delete/DeleteById Query Params**: Optional URL query via variadic `Params`. Existing body-only (or two-arg) call sites remain valid.
* **DataEngine Nested Rest**: `rest.UntypedVMSRest.DataEngine` / `rest.TypedVMSRest.DataEngine` expose serverless APIs under `/api/{version}/serverless/...` — resources: `container-registries`, `kubernetes-clusters`, `kubernetes-secrets`, `mtls-authentication-credentials`, `functions`, `pipelines`, `data-engine`, `triggers/schedule`, `triggers/element`.
* **DataEngine Pagination**: Cursor-based iterators for serverless list endpoints.

NOTES:

* Typed codegen still omits Pipeline Create/Update and KubernetesSecret Create when request-body schemas are ambiguous; untyped facades retain the OpenAPI verbs (`C`/`U` where applicable). Prefer untyped `Params` or follow-up OpenAPI/codegen fixes for those typed methods.

## 0.160.0

BUG FIXES:

* **JWT Token Refresh Coalescing**: Concurrent `authorize()` calls that overlap an in-flight JWT acquire or refresh now wait for that request and reuse its token instead of issuing extra `/api/token/` or `/api/token/refresh/` calls.

## 0.156.0

ENHANCEMENTS:

* **Record Display Names**: Human-readable resource names (e.g. `View`, `VTask`) are inferred from record `url` fields for table output and pluralization.

## 0.150.0

BREAKING CHANGES:

* **Typed Search Expressions**: Removed `expr.S` / `expr.I` aliases; use `expr.Str(...)` / `expr.Int(...)` for exact match.

ENHANCEMENTS:

* **VAST 5.5 API Coverage**: Continued OpenAPI/swagger schema refreshes and regenerated typed/untyped resources for VAST 5.5 endpoints.

BUG FIXES:

* **OpenAPI Path Params**: Autogen extra methods now interpolate all OpenAPI path parameters correctly.
* **Non-Paginated Single-Object Responses**: Fixed parsing when a non-paginated list endpoint returns a single object.
* **Async Results**: Correctly treat HTTP 200/201/202 responses as async task results where applicable.

## 0.145.0

BREAKING CHANGES:

* **Typed Search Expressions**: Typed `*SearchParams` string/int fields are now `expr.StrField` / `expr.IntField` instead of plain `string` / `int64`. Pass exact values via `expr.Str(...)` / `expr.Int(...)`, or use Django-style lookups (`Contains`, `GTE`, `In`, etc.). See `docs/typed-expressions.md`.

ENHANCEMENTS:

* **Typed Search Expressions**: Full expression helpers for typed resource searches without falling back to `RawData`.
* **RawData Merge**: `RawData` is merged with typed search fields instead of replacing them.

## 0.142.0

ENHANCEMENTS:

* **VAST 5.5 Resources**: Added OpenAPI-autogenerated typed/untyped methods and resources for REST API v5.5.
* **Autogen Extra Methods**: Extra methods are auto-discovered from the OpenAPI schema; manual `+apiall` annotations are no longer required.

## 0.141.0

BUG FIXES:

* **`omitempty` Nested Structs**: `NewParamsFromStruct` now omits zero-value nested structs tagged `omitempty`.

## 0.140.0

BREAKING CHANGES:

* **Config Validation Errors**: `VMSConfig.Validate` and host validation return errors instead of panicking. Callers (including client constructors) must handle validation errors.

## 0.130.0

BUG FIXES:

* **JWT Auth Concurrency**: Prevent concurrent JWT token acquire/refresh races under parallel requests.

## 0.123.0

ENHANCEMENTS:

* **Flexible Bool Parsing**: Unmarshal accepts common string bool forms (`"true"`, `"false"`, `"1"`, `"0"`, `"yes"`, `"no"`).

## 0.113.0

ENHANCEMENTS:

* **`RespectProxy` Config**: New `VMSConfig.RespectProxy` flag controls whether the HTTP client honors `HTTP_PROXY` / `HTTPS_PROXY` / `NO_PROXY` (opt-in per client).

## 0.112.0

ENHANCEMENTS:

* **Proxy Environment Variable Support**: The HTTP client now respects standard proxy environment variables (`HTTP_PROXY`, `HTTPS_PROXY`, `NO_PROXY`) for routing requests through proxy servers.

## 0.109.0

BREAKING CHANGES:

* **EmptyRecord Removed**: The `EmptyRecord` type has been completely removed from the library. All methods that previously returned `EmptyRecord` now return `Record` instead.
 
ENHANCEMENTS:

* **Async Task Processing Utilities**: Added new helper functions in the `untyped` package for simplified async task handling
  * `MaybeWaitAsyncResult(record, rest, timeout)`: Automatically detects and waits for async tasks with a timeout
  * `MaybeWaitAsyncResultWithContext(ctx, record, rest, timeout)`: Context-aware version with timeout support

## 0.106.0

ENHANCEMENTS:

* **Vastix TUI**: Added vastix, a Terminal User Interface (TUI) application for interactive testing and exploration of go-vast-client resources
* **Iterator Support**: Added comprehensive iterator functionality for handling both paginated and non-paginated API responses
  * New `Iterator` interface with idiomatic Go methods: `Next() (RecordSet, error)`, `Previous() (RecordSet, error)`, `HasNext()`, `HasPrevious()`, `Reset() (RecordSet, error)`, `All() (RecordSet, error)`, `Count()`, `PageSize()`
  * Added `GetIterator(params, pageSize)` and `GetIteratorWithContext(ctx, params, pageSize)` methods to all resources
  * Automatic detection of paginated vs non-paginated responses
  * Support for bidirectional navigation (forward and backward)
  * Lazy loading of pages for memory efficiency
  * Comprehensive documentation and examples in `docs/iterators.md`
  * Pagination envelope unwrapping removed from interceptors - Iterator handles it directly
  * `List()` now uses `GetIterator().All()` internally - Iterator is the base abstraction
  * Global `PageSize` configuration in `VMSConfig` (default: 0 means no page_size param, let server decide)
  * Can override page size per iterator, or use 0 to omit page_size parameter

## 0.103.0

ENHANCEMENTS:

* **Monitor Resource**: Fixed query parameter encoding for `prop_list` in ad-hoc metrics queries to properly send multiple parameters instead of comma-separated values

## 0.100.0

NOTES:

* The REST client has been **split into two distinct client types** to provide flexibility for different use cases:
  * **Typed Client** (`NewTypedVMSRest`): Provides strongly-typed structs for requests and responses with compile-time type safety, IDE auto-completion, and clear API contracts. Recommended for most use cases.
  * **Untyped Client** (`NewVMSRest`): Uses flexible `map[string]any` for data handling. Useful for dynamic scenarios and prototyping.

* The client now supports **full API coverage** for VAST 5.4, with all endpoints autogenerated from the OpenAPI specification

* Resources are now organized by URL structure, with sub-resources becoming **"extra methods"** on their parent resources

BREAKING CHANGES:

* **UserKeys resource removed**: User access key (S3 keys) operations are now available as extra methods on the `Users` resource (via `/users/{id}/access_keys/` endpoints). Use `Users.UserAccessKeys_POST()` to create keys, `Users.UserAccessKeys_DELETE()` to delete keys, and `Users.UserAccessKeys_PATCH()` to enable/disable keys.

* **NonLocalUsers resource removed**: Non-local user operations are now part of the `Users` resource. Use the `Users.UserQuery_GET()` method with appropriate query parameters (via `/users/query/` endpoint).

* **NonLocalGroups resource removed**: Non-local group operations are now part of the `Groups` resource. Use the `Groups.GroupQuery_GET()` method with appropriate query parameters (via `/groups/query/` endpoint).

* **Resource structure reorganized**: All resources now follow a consistent autogenerated pattern:
  * Standard CRUD operations: `List`, `Get`, `Create`, `Update`, `Delete`
  * Sub-resource operations available as "extra methods" with descriptive names based on the endpoint path
  * Extra methods located in `resources/typed/` for typed client and `resources/untyped/` for untyped client

ENHANCEMENTS:

* **Typed Client**: Complete typed coverage for all VAST API resources with strongly-typed request/response models
* **Autogenerated Code**: All resource methods are now generated from OpenAPI specification, ensuring API consistency and reducing maintenance overhead
* **Extra Methods**: Sub-resource operations (like user keys, tenant data, queries) are now available as clearly named methods on parent resources
* **Improved API Coverage**: Full support for all VAST 5.4 API endpoints
* **Better Documentation**: All generated methods include inline documentation with endpoint paths and descriptions

## 0.54.0 and earlier

See git history for earlier releases.
