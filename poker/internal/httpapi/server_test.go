package httpapi

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"ai-poker/poker/internal/app"
	"ai-poker/poker/internal/oneapi"
)

func TestPasscodeSessionProtectsBootstrap(t *testing.T) {
	store, err := app.OpenStore(t.TempDir(), 100_000, []string{"alice"})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetPasscode("alice", "correct-horse"); err != nil {
		t.Fatal(err)
	}
	handler := New(store, oneapi.New("", ""), Config{
		AdminSecret: "admin", AuthMode: "passcode", SessionSecret: "test-session-secret",
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	server := httptest.NewServer(handler)
	defer server.Close()

	unauthorized, _ := http.Get(server.URL + "/api/bootstrap")
	if unauthorized.StatusCode != http.StatusUnauthorized {
		t.Fatalf("bootstrap without session: %d", unauthorized.StatusCode)
	}

	payload, _ := json.Marshal(map[string]any{"user_id": "alice", "passcode": "correct-horse"})
	response, err := http.Post(server.URL+"/api/auth/login", "application/json", bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusOK || len(response.Cookies()) == 0 {
		t.Fatalf("login status=%d cookies=%d", response.StatusCode, len(response.Cookies()))
	}
	req, _ := http.NewRequest(http.MethodGet, server.URL+"/api/bootstrap", nil)
	req.AddCookie(response.Cookies()[0])
	authorized, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer authorized.Body.Close()
	if authorized.StatusCode != http.StatusOK {
		t.Fatalf("bootstrap with session: %d", authorized.StatusCode)
	}
}

func TestHealthReportsOneAPI(t *testing.T) {
	one := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer one.Close()
	store, _ := app.OpenStore(t.TempDir(), 100_000, []string{"alice"})
	handler := New(store, oneapi.New(one.URL, "admin"), Config{AdminSecret: "admin", AuthMode: "demo", SessionSecret: "session"}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if recorder.Code != http.StatusOK || !bytes.Contains(recorder.Body.Bytes(), []byte(`"one_api":"ok"`)) {
		t.Fatalf("health response: %d %s", recorder.Code, recorder.Body.String())
	}
}

func TestAdminHasSeparateSessionAndState(t *testing.T) {
	store, _ := app.OpenStore(t.TempDir(), 100_000, []string{"alice"})
	handler := New(store, oneapi.New("", ""), Config{
		AdminSecret: "admin-secret", AuthMode: "passcode", SessionSecret: "session-secret",
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	server := httptest.NewServer(handler)
	defer server.Close()

	response, _ := http.Get(server.URL + "/api/admin/state")
	if response.StatusCode != http.StatusUnauthorized {
		t.Fatalf("admin state without admin session: %d", response.StatusCode)
	}
	payload, _ := json.Marshal(map[string]any{"secret": "admin-secret"})
	login, err := http.Post(server.URL+"/api/admin/login", "application/json", bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	if login.StatusCode != http.StatusOK || len(login.Cookies()) == 0 {
		t.Fatalf("admin login status=%d cookies=%d", login.StatusCode, len(login.Cookies()))
	}
	req, _ := http.NewRequest(http.MethodGet, server.URL+"/api/admin/state", nil)
	req.AddCookie(login.Cookies()[0])
	stateResponse, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(stateResponse.Body)
	_ = stateResponse.Body.Close()
	if stateResponse.StatusCode != http.StatusOK || bytes.Contains(body, []byte(`"deck"`)) {
		t.Fatalf("admin state leaked private deck: %d %s", stateResponse.StatusCode, body)
	}
}

func TestMemberBootstrapDoesNotExposeAdminData(t *testing.T) {
	store, _ := app.OpenStore(t.TempDir(), 100_000, []string{"alice", "bob"})
	_ = store.SetPasscode("alice", "correct-horse")
	_ = store.BindOneAPI("bob", 22)
	handler := New(store, oneapi.New("", ""), Config{
		AdminSecret: "admin", AuthMode: "passcode", SessionSecret: "session-secret",
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	server := httptest.NewServer(handler)
	defer server.Close()
	payload, _ := json.Marshal(map[string]any{"user_id": "alice", "passcode": "correct-horse"})
	login, _ := http.Post(server.URL+"/api/auth/login", "application/json", bytes.NewReader(payload))
	req, _ := http.NewRequest(http.MethodGet, server.URL+"/api/bootstrap", nil)
	req.AddCookie(login.Cookies()[0])
	response, _ := http.DefaultClient.Do(req)
	body, _ := io.ReadAll(response.Body)
	_ = response.Body.Close()
	if bytes.Contains(body, []byte(`"ledger"`)) || bytes.Contains(body, []byte(`"one_api_user_id":22`)) || bytes.Contains(body, []byte(`"deck"`)) {
		t.Fatalf("member response leaked admin/private data: %s", body)
	}
}

func TestPasscodeSessionIgnoresSpoofedUserHeader(t *testing.T) {
	store, _ := app.OpenStore(t.TempDir(), 100_000, []string{"alice", "bob"})
	_ = store.SetPasscode("bob", "bob-password")
	_ = store.Allocate("alice", 11_000)
	_ = store.Allocate("bob", 22_000)
	handler := New(store, oneapi.New("", ""), Config{
		AdminSecret: "admin", AuthMode: "passcode", SessionSecret: "session-secret",
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	server := httptest.NewServer(handler)
	defer server.Close()

	payload, _ := json.Marshal(map[string]any{"user_id": "bob", "passcode": "bob-password"})
	login, _ := http.Post(server.URL+"/api/auth/login", "application/json", bytes.NewReader(payload))
	req, _ := http.NewRequest(http.MethodGet, server.URL+"/api/bootstrap?user=alice", nil)
	req.Header.Set("X-User-ID", "alice")
	req.AddCookie(login.Cookies()[0])
	response, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var result struct {
		Me app.Member `json:"me"`
	}
	if err := json.NewDecoder(response.Body).Decode(&result); err != nil {
		t.Fatal(err)
	}
	if result.Me.ID != "bob" || result.Me.Available != 22_000 {
		t.Fatalf("spoofed identity won: got member=%q available=%d", result.Me.ID, result.Me.Available)
	}
}
