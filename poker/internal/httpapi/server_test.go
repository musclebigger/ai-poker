package httpapi

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"ai-poker/poker/internal/app"
)

func openHTTPTestStore(t *testing.T, members []string) *app.Store {
	t.Helper()
	store, err := app.OpenStore(t.TempDir(), 100_000)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	for _, name := range members {
		if _, err := store.RegisterMember(name, "test-passcode"); err != nil {
			t.Fatal(err)
		}
	}
	if len(store.Snapshot().Tables) == 0 {
		if _, err := store.CreateTable("测试桌", 50, 100); err != nil {
			t.Fatal(err)
		}
	}
	return store
}

func TestPasscodeSessionProtectsBootstrap(t *testing.T) {
	store := openHTTPTestStore(t, []string{"alice"})
	if err := store.SetPasscode("alice", "correct-horse"); err != nil {
		t.Fatal(err)
	}
	handler := New(store, Config{
		AdminSecret: "admin", SessionSecret: "test-session-secret",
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
	sessionCookie := response.Cookies()[0]
	if sessionCookie.Name != "ai_poker_session" || !sessionCookie.HttpOnly || sessionCookie.SameSite != http.SameSiteStrictMode || sessionCookie.Path != "/" {
		t.Fatalf("unsafe member cookie: %#v", sessionCookie)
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

func TestAdminHasSeparateSessionAndState(t *testing.T) {
	store := openHTTPTestStore(t, []string{"alice"})
	handler := New(store, Config{
		AdminSecret: "admin-secret", SessionSecret: "session-secret",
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
	adminCookie := login.Cookies()[0]
	if adminCookie.Name != "ai_poker_admin" || !adminCookie.HttpOnly || adminCookie.SameSite != http.SameSiteStrictMode || adminCookie.Path != "/" {
		t.Fatalf("unsafe admin cookie: %#v", adminCookie)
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

func TestAdminCanRemoveMember(t *testing.T) {
	store := openHTTPTestStore(t, []string{"alice", "bob"})
	if err := store.Allocate("bob", 5_000); err != nil {
		t.Fatal(err)
	}
	handler := New(store, Config{
		AdminSecret: "admin-secret", SessionSecret: "session-secret",
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	server := httptest.NewServer(handler)
	defer server.Close()

	anonymous, err := http.NewRequest(http.MethodDelete, server.URL+"/api/admin/members/bob", nil)
	if err != nil {
		t.Fatal(err)
	}
	anonymousResponse, err := http.DefaultClient.Do(anonymous)
	if err != nil {
		t.Fatal(err)
	}
	_ = anonymousResponse.Body.Close()
	if anonymousResponse.StatusCode != http.StatusUnauthorized {
		t.Fatalf("removing a member without an admin session: %d", anonymousResponse.StatusCode)
	}
	if _, ok := store.Member("bob"); !ok {
		t.Fatal("anonymous request removed the member")
	}

	payload, _ := json.Marshal(map[string]any{"secret": "admin-secret"})
	login, err := http.Post(server.URL+"/api/admin/login", "application/json", bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	_ = login.Body.Close()
	if login.StatusCode != http.StatusOK || len(login.Cookies()) == 0 {
		t.Fatalf("admin login status=%d cookies=%d", login.StatusCode, len(login.Cookies()))
	}

	remove, _ := http.NewRequest(http.MethodDelete, server.URL+"/api/admin/members/bob", nil)
	remove.AddCookie(login.Cookies()[0])
	removeResponse, err := http.DefaultClient.Do(remove)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(removeResponse.Body)
	_ = removeResponse.Body.Close()
	if removeResponse.StatusCode != http.StatusOK {
		t.Fatalf("remove member: %d %s", removeResponse.StatusCode, body)
	}

	stateRequest, _ := http.NewRequest(http.MethodGet, server.URL+"/api/admin/state", nil)
	stateRequest.AddCookie(login.Cookies()[0])
	stateResponse, err := http.DefaultClient.Do(stateRequest)
	if err != nil {
		t.Fatal(err)
	}
	stateBody, _ := io.ReadAll(stateResponse.Body)
	_ = stateResponse.Body.Close()
	if bytes.Contains(stateBody, []byte(`"id":"bob","name"`)) {
		t.Fatalf("removed member still listed in admin state: %s", stateBody)
	}
	if !bytes.Contains(stateBody, []byte(`"id":"alice","name"`)) {
		t.Fatalf("unrelated member missing from admin state: %s", stateBody)
	}
	if !bytes.Contains(stateBody, []byte(`"kind":"member-removed"`)) {
		t.Fatalf("removal was not recorded in the ledger: %s", stateBody)
	}

	again, _ := http.NewRequest(http.MethodDelete, server.URL+"/api/admin/members/bob", nil)
	again.AddCookie(login.Cookies()[0])
	againResponse, err := http.DefaultClient.Do(again)
	if err != nil {
		t.Fatal(err)
	}
	_ = againResponse.Body.Close()
	if againResponse.StatusCode != http.StatusBadRequest {
		t.Fatalf("removing a missing member should fail with 400, got %d", againResponse.StatusCode)
	}
}

func TestMemberBootstrapDoesNotExposeAdminData(t *testing.T) {
	store := openHTTPTestStore(t, []string{"alice", "bob"})
	_ = store.SetPasscode("alice", "correct-horse")
	handler := New(store, Config{
		AdminSecret: "admin", SessionSecret: "session-secret",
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
	if bytes.Contains(body, []byte(`"ledger"`)) || bytes.Contains(body, []byte(`"one_api_user_id"`)) || bytes.Contains(body, []byte(`"deck"`)) || bytes.Contains(body, []byte(`One API`)) {
		t.Fatalf("member response leaked admin/private data: %s", body)
	}
	// The team pool totals and the team roster belong to the administrator.
	// Members must not receive either, not even as a hidden field.
	if bytes.Contains(body, []byte(`"pool"`)) || bytes.Contains(body, []byte(`"members"`)) || bytes.Contains(body, []byte(`"bob"`)) {
		t.Fatalf("member response leaked team pool or roster: %s", body)
	}

	adminPayload, _ := json.Marshal(map[string]any{"secret": "admin"})
	adminLogin, _ := http.Post(server.URL+"/api/admin/login", "application/json", bytes.NewReader(adminPayload))
	adminReq, _ := http.NewRequest(http.MethodGet, server.URL+"/api/admin/state", nil)
	adminReq.AddCookie(adminLogin.Cookies()[0])
	adminResponse, _ := http.DefaultClient.Do(adminReq)
	adminBody, _ := io.ReadAll(adminResponse.Body)
	_ = adminResponse.Body.Close()
	if adminResponse.StatusCode != http.StatusOK ||
		!bytes.Contains(adminBody, []byte(`"pool"`)) ||
		!bytes.Contains(adminBody, []byte(`"members"`)) ||
		!bytes.Contains(adminBody, []byte(`"bob"`)) {
		t.Fatalf("admin state lost team pool or roster: %d %s", adminResponse.StatusCode, adminBody)
	}
}

func TestPasscodeSessionIgnoresSpoofedUserHeader(t *testing.T) {
	store := openHTTPTestStore(t, []string{"alice", "bob"})
	_ = store.SetPasscode("bob", "bob-password")
	_ = store.Allocate("alice", 11_000)
	_ = store.Allocate("bob", 22_000)
	handler := New(store, Config{
		AdminSecret: "admin", SessionSecret: "session-secret",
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
		Me struct {
			ID    string `json:"id"`
			Chips int64  `json:"chips"`
		} `json:"me"`
	}
	if err := json.NewDecoder(response.Body).Decode(&result); err != nil {
		t.Fatal(err)
	}
	if result.Me.ID != "bob" || result.Me.Chips != 22_000 {
		t.Fatalf("spoofed identity won: got member=%q chips=%d", result.Me.ID, result.Me.Chips)
	}
}

func TestLoginConfigurationDoesNotEnumerateAccounts(t *testing.T) {
	store := openHTTPTestStore(t, []string{"alice", "bob"})
	handler := New(store, Config{
		AdminSecret: "admin", SessionSecret: "session-secret",
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/auth/config", nil))
	if recorder.Code != http.StatusOK || bytes.Contains(recorder.Body.Bytes(), []byte("alice")) || bytes.Contains(recorder.Body.Bytes(), []byte("bob")) {
		t.Fatalf("login configuration enumerated accounts: %d %s", recorder.Code, recorder.Body.String())
	}
}

func TestAdminAPIRequiresCookieNotSecretHeader(t *testing.T) {
	store := openHTTPTestStore(t, []string{"alice"})
	handler := New(store, Config{
		AdminSecret: "admin-secret", SessionSecret: "session-secret",
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	req := httptest.NewRequest(http.MethodGet, "/api/admin/state", nil)
	req.Header.Set("X-Admin-Secret", "admin-secret")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, req)
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("admin secret header bypassed cookie login: %d", recorder.Code)
	}
}

func TestPasscodeResetRevokesExistingCookie(t *testing.T) {
	store := openHTTPTestStore(t, []string{"alice"})
	_ = store.SetPasscode("alice", "first-password")
	handler := New(store, Config{
		AdminSecret: "admin", SessionSecret: "session-secret",
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	server := httptest.NewServer(handler)
	defer server.Close()

	payload, _ := json.Marshal(map[string]any{"user_id": "alice", "passcode": "first-password"})
	login, _ := http.Post(server.URL+"/api/auth/login", "application/json", bytes.NewReader(payload))
	if login.StatusCode != http.StatusOK || len(login.Cookies()) == 0 {
		t.Fatalf("login failed: %d", login.StatusCode)
	}
	oldCookie := login.Cookies()[0]
	if err := store.SetPasscode("alice", "second-password"); err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest(http.MethodGet, server.URL+"/api/bootstrap", nil)
	req.AddCookie(oldCookie)
	response, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusUnauthorized {
		t.Fatalf("password reset did not revoke old cookie: %d", response.StatusCode)
	}
}

// Only the winner of the settled hand may publish it, and once published every
// seated member sees the cards.
func TestOnlyWinnerMayRevealWinningHand(t *testing.T) {
	store := openHTTPTestStore(t, []string{"alice", "bob"})
	_ = store.SetPasscode("alice", "alice-passcode")
	_ = store.SetPasscode("bob", "bob-passcode")
	_ = store.Allocate("alice", 40_000)
	_ = store.Allocate("bob", 40_000)
	var tableID string
	for id := range store.Snapshot().Tables {
		tableID = id
	}
	if err := store.Join(tableID, "alice"); err != nil {
		t.Fatal(err)
	}
	if err := store.Join(tableID, "bob"); err != nil {
		t.Fatal(err)
	}
	if err := store.Start(tableID); err != nil {
		t.Fatal(err)
	}
	table := store.Snapshot().Tables[tableID]
	if err := store.Act(tableID, table.Seats[table.Turn].UserID, "fold", 0); err != nil {
		t.Fatal(err)
	}
	winner := store.Snapshot().Tables[tableID].LastResult.Reveals[0].UserID
	loser := "alice"
	if winner == "alice" {
		loser = "bob"
	}

	handler := New(store, Config{
		AdminSecret: "admin", SessionSecret: "session-secret",
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	server := httptest.NewServer(handler)
	defer server.Close()

	cookies := make(map[string]*http.Cookie, 2)
	for _, name := range []string{"alice", "bob"} {
		payload, _ := json.Marshal(map[string]any{"user_id": name, "passcode": name + "-passcode"})
		response, err := http.Post(server.URL+"/api/auth/login", "application/json", bytes.NewReader(payload))
		if err != nil {
			t.Fatal(err)
		}
		cookies[name] = response.Cookies()[0]
		_ = response.Body.Close()
	}
	revealAs := func(name string, show bool) int {
		body, _ := json.Marshal(map[string]any{"show": show})
		request, _ := http.NewRequest(http.MethodPost, server.URL+"/api/tables/"+tableID+"/reveal", bytes.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		request.AddCookie(cookies[name])
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		return response.StatusCode
	}

	if code := revealAs(loser, true); code != http.StatusBadRequest {
		t.Fatalf("non-winner reveal accepted: %d", code)
	}
	if code := revealAs(winner, true); code != http.StatusOK {
		t.Fatalf("winner reveal rejected: %d", code)
	}

	request, _ := http.NewRequest(http.MethodGet, server.URL+"/api/bootstrap", nil)
	request.AddCookie(cookies[loser])
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var payload struct {
		Tables []struct {
			ID         string `json:"id"`
			LastResult *struct {
				Reveals []struct {
					UserID string `json:"user_id"`
					Hole   []any  `json:"hole"`
				} `json:"reveals"`
			} `json:"last_result"`
		} `json:"tables"`
	}
	if err := json.NewDecoder(response.Body).Decode(&payload); err != nil {
		t.Fatal(err)
	}
	for _, view := range payload.Tables {
		if view.ID != tableID || view.LastResult == nil || len(view.LastResult.Reveals) == 0 {
			continue
		}
		if len(view.LastResult.Reveals[0].Hole) != 2 {
			t.Fatalf("shown hand missing from the table view: %+v", view.LastResult.Reveals)
		}
		return
	}
	t.Fatal("settled hand missing from bootstrap")
}

// The console must be able to delete a room it created, and only an
// administrator may do it.
func TestAdminCanCreateAndDeleteATable(t *testing.T) {
	store := openHTTPTestStore(t, []string{"alice", "bob"})
	handler := New(store, Config{
		AdminSecret: "admin", SessionSecret: "session-secret",
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	server := httptest.NewServer(handler)
	defer server.Close()

	loginBody, _ := json.Marshal(map[string]any{"secret": "admin"})
	login, err := http.Post(server.URL+"/api/admin/login", "application/json", bytes.NewReader(loginBody))
	if err != nil {
		t.Fatal(err)
	}
	adminCookie := login.Cookies()[0]
	_ = login.Body.Close()

	createBody, _ := json.Marshal(map[string]any{"name": "临时桌", "small_blind": 50, "big_blind": 100})
	createReq, _ := http.NewRequest(http.MethodPost, server.URL+"/api/admin/tables", bytes.NewReader(createBody))
	createReq.Header.Set("Content-Type", "application/json")
	createReq.AddCookie(adminCookie)
	create, err := http.DefaultClient.Do(createReq)
	if err != nil {
		t.Fatal(err)
	}
	var created struct {
		TableID string `json:"table_id"`
	}
	if err := json.NewDecoder(create.Body).Decode(&created); err != nil {
		t.Fatal(err)
	}
	_ = create.Body.Close()
	if create.StatusCode != http.StatusCreated || created.TableID == "" {
		t.Fatalf("table not created: %d", create.StatusCode)
	}

	remove := func(cookie *http.Cookie) int {
		request, _ := http.NewRequest(http.MethodDelete, server.URL+"/api/admin/tables/"+created.TableID, nil)
		if cookie != nil {
			request.AddCookie(cookie)
		}
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		return response.StatusCode
	}
	if code := remove(nil); code != http.StatusUnauthorized {
		t.Fatalf("anonymous delete accepted: %d", code)
	}
	if code := remove(adminCookie); code != http.StatusOK {
		t.Fatalf("admin delete failed: %d", code)
	}
	if _, ok := store.Snapshot().Tables[created.TableID]; ok {
		t.Fatal("table survived the delete")
	}
	if code := remove(adminCookie); code != http.StatusBadRequest {
		t.Fatalf("deleting a missing table returned %d", code)
	}
}

// The front end is normally embedded, but a designer must be able to point the
// service at the web/ directory and refresh instead of rebuilding the binary.
func TestServesFrontEndFromDiskWhenConfigured(t *testing.T) {
	dir := t.TempDir()
	page := []byte("<!doctype html><title>disk copy</title>")
	if err := os.WriteFile(filepath.Join(dir, "index.html"), page, 0o600); err != nil {
		t.Fatal(err)
	}
	store := openHTTPTestStore(t, []string{"alice"})
	handler := New(store, Config{
		AdminSecret: "admin", SessionSecret: "test-session-secret", WebDir: dir,
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	server := httptest.NewServer(handler)
	defer server.Close()

	response, err := http.Get(server.URL + "/index.html")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(response.Body)
	if response.StatusCode != http.StatusOK || !bytes.Equal(body, page) {
		t.Fatalf("disk front end not served: status=%d body=%q", response.StatusCode, body)
	}
}

// Without POKER_WEB_DIR the binary must still carry the whole UI: the embed is
// what makes the deployment a single file.
func TestEmbedsFrontEndByDefault(t *testing.T) {
	store := openHTTPTestStore(t, []string{"alice"})
	handler := New(store, Config{
		AdminSecret: "admin", SessionSecret: "test-session-secret",
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	server := httptest.NewServer(handler)
	defer server.Close()

	for _, path := range []string{"/index.html", "/admin.html", "/app.js", "/styles.css"} {
		response, err := http.Get(server.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != http.StatusOK {
			t.Fatalf("embedded asset %s: %d", path, response.StatusCode)
		}
	}
}
func TestPlayerRegistrationCreatesSessionAndProtectsExistingAccounts(t *testing.T) {
	store := openHTTPTestStore(t, []string{"alice"})
	handler := New(store, Config{AdminSecret: "admin", SessionSecret: "session"}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	register := func(payload string) *httptest.ResponseRecorder {
		response := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodPost, "/api/auth/register", bytes.NewBufferString(payload))
		request.Header.Set("Content-Type", "application/json")
		handler.ServeHTTP(response, request)
		return response
	}
	for _, payload := range []string{
		`{"user_id":"alice","passcode":"new-password"}`,
		`{"user_id":"invalid account","passcode":"new-password"}`,
		`{"user_id":"new-player","passcode":"short"}`,
	} {
		if response := register(payload); response.Code != http.StatusBadRequest {
			t.Fatalf("unexpected registration status: %d", response.Code)
		}
	}
	response := register(`{"user_id":" New-Player ","passcode":"new-password"}`)
	cookies := response.Result().Cookies()
	if response.Code != http.StatusCreated || len(cookies) != 1 || !cookies[0].HttpOnly {
		t.Fatalf("registration status=%d cookies=%d", response.Code, len(cookies))
	}
	if !store.Authenticate("new-player", "new-password") {
		t.Fatal("registered credentials cannot authenticate")
	}
	if response := register(`{"user_id":"NEW-PLAYER","passcode":"replacement-password"}`); response.Code != http.StatusBadRequest {
		t.Fatalf("duplicate registration status=%d", response.Code)
	}
	if store.Authenticate("new-player", "replacement-password") {
		t.Fatal("duplicate registration changed the password")
	}
	member, ok := store.Member("new-player")
	if !ok || member.Available != 0 {
		t.Fatal("new member should start with no allocated chips")
	}
	bootstrap := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/bootstrap", nil)
	request.AddCookie(cookies[0])
	handler.ServeHTTP(bootstrap, request)
	if bootstrap.Code != http.StatusOK {
		t.Fatalf("bootstrap with registration session: %d", bootstrap.Code)
	}
}
