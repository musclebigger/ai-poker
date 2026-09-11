package oneapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestIssueCallsAdminTopUp(t *testing.T) {
	var received map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/topup" || r.Header.Get("Authorization") != "admin-token" {
			t.Fatalf("unexpected request: %s auth=%s", r.URL.Path, r.Header.Get("Authorization"))
		}
		_ = json.NewDecoder(r.Body).Decode(&received)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true})
	}))
	defer server.Close()

	result := New(server.URL, "admin-token").Issue(context.Background(), 42, 12_345, "order-1")
	if result.Status != "issued" || received["user_id"].(float64) != 42 || received["quota"].(float64) != 12_345 {
		t.Fatalf("unexpected result=%#v payload=%#v", result, received)
	}
}

func TestIssueRejectsOneAPIFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "message": "额度不足"})
	}))
	defer server.Close()
	result := New(server.URL, "admin-token").Issue(context.Background(), 42, 100, "order-2")
	if result.Status != "rejected" || result.Message != "额度不足" {
		t.Fatalf("unexpected result: %#v", result)
	}
}

func TestIssueWithoutCredentialsIsSimulated(t *testing.T) {
	if got := New("", "").Issue(context.Background(), 1, 100, "order"); got.Status != "simulated" {
		t.Fatalf("unexpected result: %#v", got)
	}
}

func TestLookupUserAndHealth(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/status":
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true})
		case "/api/user/42":
			if r.Header.Get("Authorization") != "admin-token" {
				t.Fatal("missing admin token")
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{"id": 42, "username": "alice", "quota": 9000}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	client := New(server.URL, "admin-token")
	if err := client.Health(context.Background()); err != nil {
		t.Fatal(err)
	}
	user, err := client.LookupUser(context.Background(), 42)
	if err != nil || user.Username != "alice" || user.Quota != 9000 {
		t.Fatalf("lookup: user=%#v err=%v", user, err)
	}
}
