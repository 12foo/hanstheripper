package api

import (
	"math"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"hanstheripper/internal/config"
	"hanstheripper/internal/sysstat"
)

// systemTestHandler serves the system readouts from fixture files instead of
// the live host, so the test does not depend on the machine it runs on.
func systemTestHandler(t *testing.T, dir, staging string) http.Handler {
	t.Helper()

	cfg := config.Default()
	cfg.StagingDir = staging

	return New(Options{
		Config: config.NewStore(cfg),
		System: sysstat.New(sysstat.Options{
			ProcStat:    filepath.Join(dir, "stat"),
			ProcMeminfo: filepath.Join(dir, "meminfo"),
			ThermalDir:  filepath.Join(dir, "thermal"),
			HwmonDir:    filepath.Join(dir, "hwmon"),
		}),
	})
}

func TestSystemReadouts(t *testing.T) {
	dir := t.TempDir()
	staging := filepath.Join(dir, "staging")
	if err := os.MkdirAll(staging, 0o755); err != nil {
		t.Fatalf("create staging: %v", err)
	}

	statPath := filepath.Join(dir, "stat")
	if err := os.WriteFile(statPath, []byte("cpu  100 0 100 800 0 0 0 0 0 0\n"), 0o644); err != nil {
		t.Fatalf("write stat: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "meminfo"),
		[]byte("MemTotal: 8388608 kB\nMemAvailable: 3145728 kB\n"), 0o644); err != nil {
		t.Fatalf("write meminfo: %v", err)
	}

	// The reader primes itself from the counters above when it is created;
	// the rewrite gives the request a full second of CPU time to compare
	// against, of which a tenth was busy.
	handler := systemTestHandler(t, dir, staging)
	if err := os.WriteFile(statPath, []byte("cpu  200 0 100 1700 0 0 0 0 0 0\n"), 0o644); err != nil {
		t.Fatalf("rewrite stat: %v", err)
	}

	rec, body := do(t, handler, http.MethodGet, "/api/system", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/system = %d, want 200: %s", rec.Code, rec.Body.String())
	}

	percent, ok := body["cpu_percent"].(float64)
	if !ok {
		t.Fatalf("cpu_percent is %v, want a number", body["cpu_percent"])
	}
	if math.Abs(percent-10) > 1e-9 {
		t.Errorf("cpu_percent = %v, want 10", percent)
	}

	if body["memory_total_bytes"] != float64(8388608*1024) {
		t.Errorf("memory_total_bytes = %v, want %d", body["memory_total_bytes"], 8388608*1024)
	}
	if body["memory_used_bytes"] != float64((8388608-3145728)*1024) {
		t.Errorf("memory_used_bytes = %v, want %d", body["memory_used_bytes"], (8388608-3145728)*1024)
	}

	// This fixture has no sensors, so the temperature is absent rather than
	// zero.
	if body["cpu_temperature_c"] != nil {
		t.Errorf("cpu_temperature_c = %v, want null", body["cpu_temperature_c"])
	}

	free, ok := body["staging_free_bytes"].(float64)
	if !ok {
		t.Fatalf("staging_free_bytes is %v, want a number", body["staging_free_bytes"])
	}
	if free <= 0 {
		t.Errorf("staging_free_bytes = %v, want a positive value", free)
	}
}

func TestSystemReadoutsReportAMissingStagingDirectory(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "stat"),
		[]byte("cpu  100 0 100 800 0 0 0 0 0 0\n"), 0o644); err != nil {
		t.Fatalf("write stat: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "meminfo"),
		[]byte("MemTotal: 1000 kB\nMemAvailable: 400 kB\n"), 0o644); err != nil {
		t.Fatalf("write meminfo: %v", err)
	}

	handler := systemTestHandler(t, dir, filepath.Join(dir, "staging"))

	rec, body := do(t, handler, http.MethodGet, "/api/system", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/system = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if body["staging_free_bytes"] != nil || body["staging_total_bytes"] != nil {
		t.Errorf("staging space = (%v, %v) for a missing directory, want null",
			body["staging_free_bytes"], body["staging_total_bytes"])
	}
	if _, err := os.Stat(filepath.Join(dir, "staging")); !os.IsNotExist(err) {
		t.Errorf("the readout created the staging directory: %v", err)
	}
}

func TestSystemReadoutsFailWithoutTheCPUFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "meminfo"),
		[]byte("MemTotal: 1000 kB\nMemAvailable: 400 kB\n"), 0o644); err != nil {
		t.Fatalf("write meminfo: %v", err)
	}

	handler := systemTestHandler(t, dir, "")

	rec, _ := do(t, handler, http.MethodGet, "/api/system", nil)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("GET /api/system = %d, want 500: %s", rec.Code, rec.Body.String())
	}
}
