package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestDocsServeOpenAPI(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	registerDocs(router)

	spec := httptest.NewRecorder()
	router.ServeHTTP(spec, httptest.NewRequest(http.MethodGet, "/openapi.yaml", nil))
	if spec.Code != http.StatusOK {
		t.Fatalf("openapi status %d", spec.Code)
	}
	if !strings.Contains(spec.Body.String(), "openapi: 3.1.0") {
		t.Fatal("spec is not OpenAPI 3.1.0")
	}
	if !strings.Contains(spec.Body.String(), "/api/v1/compute") {
		t.Fatal("compute path missing")
	}

	page := httptest.NewRecorder()
	router.ServeHTTP(page, httptest.NewRequest(http.MethodGet, "/docs", nil))
	if page.Code != http.StatusOK {
		t.Fatalf("docs status %d", page.Code)
	}
	if !strings.Contains(page.Body.String(), "api-reference") || !strings.Contains(page.Body.String(), "/openapi.yaml") {
		t.Fatal("docs page does not point at the spec")
	}
}
