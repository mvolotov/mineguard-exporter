package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestClientGetSendsBearerToken(t *testing.T) {
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"data":{}}`))
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "mg_test_token", 0)
	var out map[string]interface{}
	if err := c.get("/networks", &out); err != nil {
		t.Fatalf("get: %v", err)
	}
	if gotAuth != "Bearer mg_test_token" {
		t.Fatalf("Authorization header = %q, want %q", gotAuth, "Bearer mg_test_token")
	}
}

func TestClientPost(t *testing.T) {
	var method string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method = r.Method
		w.Write([]byte(`{"data":{"network_active":true}}`))
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "mg_test_token", 0)
	var out fullDiagnosticsResp
	if err := c.post("/networks/1/diagnostics/run", &out); err != nil {
		t.Fatalf("post: %v", err)
	}
	if method != http.MethodPost {
		t.Fatalf("method = %q, want POST", method)
	}
}

func TestClientGetAPIError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte(`{"error":{"message":"invalid token","status":401}}`))
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "bad", 0)
	err := c.get("/networks", &map[string]interface{}{})
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !strings.Contains(err.Error(), "invalid token") {
		t.Fatalf("error = %q, want it to contain API message", err)
	}
}
