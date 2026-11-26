package openapi_schema_test

import (
	"testing"

	"github.com/vast-data/go-vast-client/openapi_schema"
)

func TestPackArchivesAreUnderPacksDir(t *testing.T) {
	for _, name := range []string{"api.tar.gz", "dataengine.tar.gz", "telemetry.tar.gz"} {
		path := "packs/" + name
		if _, err := openapi_schema.FS.ReadFile(path); err != nil {
			t.Errorf("embed.FS missing %s: %v", path, err)
		}
	}
}

func TestDataEnginePackLoads(t *testing.T) {
	paths, err := openapi_schema.GetAllPaths(openapi_schema.PackDataEngine)
	if err != nil {
		t.Fatalf("GetAllPaths(dataengine): %v", err)
	}
	if len(paths) == 0 {
		t.Fatal("expected DataEngine paths, got none")
	}
	for _, want := range []string{
		"/functions",
		"/pipelines",
		"/container-registries",
		"/kubernetes-clusters",
		"/triggers/schedule",
		"/triggers/element",
	} {
		if _, ok := paths[want]; !ok {
			// Some specs use trailing slash variants.
			if _, ok2 := paths[want+"/"]; !ok2 {
				t.Errorf("missing DataEngine path %s (have %d paths)", want, len(paths))
			}
		}
	}
}

func TestVMSPackStillLoads(t *testing.T) {
	paths, err := openapi_schema.GetAllPaths(openapi_schema.PackVMS)
	if err != nil {
		t.Fatalf("GetAllPaths(vms): %v", err)
	}
	if len(paths) == 0 {
		t.Fatal("expected VMS paths, got none")
	}
}

func TestTelemetryPackLoads(t *testing.T) {
	paths, err := openapi_schema.GetAllPaths(openapi_schema.PackTelemetry)
	if err != nil {
		t.Fatalf("GetAllPaths(telemetry): %v", err)
	}
	if len(paths) == 0 {
		t.Fatal("expected Telemetry paths, got none")
	}
	for _, want := range []string{
		"/telemetries/traces",
		"/telemetries/logs",
		"/telemetries/metrics",
		"/telemetries/trace-tree",
		"/telemetries/span-logs",
		"/telemetries/count-functions",
		"/telemetries/metrics/names",
	} {
		if _, ok := paths[want]; !ok {
			if _, ok2 := paths[want+"/"]; !ok2 {
				t.Errorf("missing Telemetry path %s (have %d paths)", want, len(paths))
			}
		}
	}
}

func TestGetRawResponseModelSchema(t *testing.T) {
	// Telemetry paginated list endpoints keep their full envelope ("data" + "pagination").
	raw, err := openapi_schema.GetRawResponseModelSchema(openapi_schema.PackTelemetry, "GET", "telemetries/traces")
	if err != nil {
		t.Fatalf("GetRawResponseModelSchema(GET telemetries/traces): %v", err)
	}
	if raw == nil || raw.Value == nil || raw.Value.Properties == nil {
		t.Fatalf("expected object schema with properties, got %+v", raw)
	}
	if _, ok := raw.Value.Properties["data"]; !ok {
		t.Error("expected raw schema to preserve envelope property 'data'")
	}
	if _, ok := raw.Value.Properties["pagination"]; !ok {
		t.Error("expected raw schema to preserve envelope property 'pagination'")
	}

	// Non-GET methods (POST/PATCH/PUT/DELETE) exercise all switch branches cleanly.
	for _, method := range []string{"POST", "PATCH", "PUT", "DELETE"} {
		schema, err := openapi_schema.GetRawResponseModelSchema(openapi_schema.PackVMS, method, "users")
		if err != nil {
			t.Errorf("GetRawResponseModelSchema(%s users) unexpected error: %v", method, err)
		}
		if schema == nil || schema.Value == nil {
			t.Errorf("GetRawResponseModelSchema(%s users) returned nil schema", method)
		}
	}

	// POST on a path with a real 201/200 response returns its schema.
	postSchema, err := openapi_schema.GetRawResponseModelSchema(openapi_schema.PackDataEngine, "POST", "functions")
	if err != nil {
		t.Fatalf("GetRawResponseModelSchema(POST functions): %v", err)
	}
	if postSchema == nil || postSchema.Value == nil {
		t.Fatal("expected non-nil schema for POST functions")
	}

	// Unsupported method returns an error.
	if _, err := openapi_schema.GetRawResponseModelSchema(openapi_schema.PackTelemetry, "OPTIONS", "telemetries/traces"); err == nil {
		t.Error("expected error for unsupported HTTP method")
	}

	// Missing resource path returns an error.
	if _, err := openapi_schema.GetRawResponseModelSchema(openapi_schema.PackTelemetry, "GET", "telemetries/does-not-exist"); err == nil {
		t.Error("expected error for missing resource path")
	}

	// Unknown pack returns an error.
	if _, err := openapi_schema.GetAllPaths(openapi_schema.Pack("unknown")); err == nil {
		t.Error("expected error for unknown pack")
	}
}

func TestTelemetryResponseModelUnwrapping(t *testing.T) {
	// Non-VMS pack with a "results" field (telemetries/metrics) must NOT unwrap "results".
	metricsSchema, err := openapi_schema.GetResponseModelSchema(openapi_schema.PackTelemetry, "GET", "telemetries/metrics")
	if err != nil {
		t.Fatalf("GetResponseModelSchema(telemetries/metrics): %v", err)
	}
	if metricsSchema == nil || metricsSchema.Value == nil || metricsSchema.Value.Properties == nil {
		t.Fatalf("expected object schema for telemetries/metrics, got %+v", metricsSchema)
	}
	if _, ok := metricsSchema.Value.Properties["results"]; !ok {
		t.Error("expected telemetries/metrics response schema to keep top-level 'results' property")
	}
	if _, ok := metricsSchema.Value.Properties["query"]; !ok {
		t.Error("expected telemetries/metrics response schema to keep top-level 'query' property")
	}

	// Unresolved lookup for telemetries/metrics must also keep "results".
	metricsUnresolved, err := openapi_schema.GetResponseModelSchemaUnresolved(openapi_schema.PackTelemetry, "GET", "telemetries/metrics")
	if err != nil {
		t.Fatalf("GetResponseModelSchemaUnresolved(telemetries/metrics): %v", err)
	}
	if metricsUnresolved == nil || metricsUnresolved.Value == nil || metricsUnresolved.Value.Properties == nil {
		t.Fatalf("expected object schema for unresolved telemetries/metrics, got %+v", metricsUnresolved)
	}
	if _, ok := metricsUnresolved.Value.Properties["results"]; !ok {
		t.Error("expected unresolved telemetries/metrics schema to keep top-level 'results' property")
	}
}
