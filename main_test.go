package main

import (
	"net/http/httptest"
	"testing"
)

func TestHealthReportsRunning(t *testing.T) {
	rec := httptest.NewRecorder()
	(&app{}).handler().ServeHTTP(rec, httptest.NewRequest("GET", "/healthz", nil))
	if rec.Code != 200 || rec.Body.String() != "gcalsync is running\n" {
		t.Fatalf("GET / returned %d %q", rec.Code, rec.Body.String())
	}
}
