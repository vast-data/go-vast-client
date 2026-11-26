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
