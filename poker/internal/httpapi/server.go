package httpapi

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"ai-poker/poker/internal/app"
	"ai-poker/poker/web"
)

type Server struct {
	store       *app.Store
	adminSecret string
	sessionKey  []byte
	hub         *hub
	log         *slog.Logger
	webDir      string
}

type Config struct {
	AdminSecret   string
	SessionSecret string
	// WebDir serves the front end from disk instead of the embedded copy, so
	// editing HTML/CSS/JS needs nothing more than a browser refresh. Empty
	// means the assets baked into the binary are used.
	WebDir string
}

func New(store *app.Store, config Config, logger *slog.Logger) http.Handler {
	s := &Server{
		store: store, adminSecret: config.AdminSecret,
		sessionKey: []byte(config.SessionSecret), hub: newHub(), log: logger,
		webDir: strings.TrimSpace(config.WebDir),
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.health)
	mux.HandleFunc("GET /api/auth/config", s.authConfig)
	mux.HandleFunc("POST /api/auth/login", s.login)
	mux.HandleFunc("POST /api/auth/register", s.register)
	mux.HandleFunc("POST /api/auth/logout", s.logout)
	mux.HandleFunc("GET /api/bootstrap", s.bootstrap)
	mux.HandleFunc("POST /api/admin/login", s.adminLogin)
	mux.HandleFunc("POST /api/admin/logout", s.adminLogout)
	mux.HandleFunc("GET /api/admin/state", s.adminState)
	mux.HandleFunc("POST /api/admin/members", s.adminAddMember)
	mux.HandleFunc("DELETE /api/admin/members/{id}", s.adminRemoveMember)
	mux.HandleFunc("POST /api/admin/tables", s.adminCreateTable)
	mux.HandleFunc("DELETE /api/admin/tables/{id}", s.adminRemoveTable)
	mux.HandleFunc("POST /api/admin/passcode", s.adminSetPasscode)
	mux.HandleFunc("POST /api/admin/allocate", s.adminAllocate)
	mux.HandleFunc("POST /api/tables/{id}/join", s.join)
	mux.HandleFunc("POST /api/tables/{id}/leave", s.leave)
	mux.HandleFunc("POST /api/tables/{id}/ready", s.prepare)
	mux.HandleFunc("POST /api/tables/{id}/start", s.prepare)
	mux.HandleFunc("POST /api/tables/{id}/actions", s.act)
	mux.HandleFunc("POST /api/tables/{id}/reveal", s.reveal)
	mux.HandleFunc("POST /api/tables/{id}/dismiss", s.dismiss)
	mux.HandleFunc("GET /events", s.events)
	mux.Handle("/", http.FileServer(http.FS(s.assets())))
	if s.webDir != "" && logger != nil {
		logger.Info("front end served from disk", "dir", s.webDir)
	}
	go s.settlementLoop()
	return s.middleware(mux)
}

// assets picks where the front end comes from: the directory named by
// POKER_WEB_DIR while designing pages, otherwise the copy embedded in the
// binary so a single executable stays self-contained.
func (s *Server) assets() fs.FS {
	if s.webDir != "" {
		return os.DirFS(s.webDir)
	}
	return web.FS()
}

func (s *Server) adminLogin(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Secret string `json:"secret"`
	}
	if !decode(w, r, &input) {
		return
	}
	provided, expected := sha256.Sum256([]byte(input.Secret)), sha256.Sum256([]byte(s.adminSecret))
	if s.adminSecret == "" || !hmac.Equal(provided[:], expected[:]) {
		time.Sleep(250 * time.Millisecond)
		writeError(w, http.StatusUnauthorized, errors.New("管理员口令不正确"))
		return
	}
	s.setAdminSession(w, r, time.Now().Add(4*time.Hour))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) adminLogout(w http.ResponseWriter, r *http.Request) {
	s.setAdminSession(w, r, time.Unix(0, 0))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) adminState(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	state := s.store.Snapshot()
	tables := make([]any, 0, len(state.Tables))
	for id := range state.Tables {
		view, _ := s.store.TableView(id, "")
		tables = append(tables, view)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"pool":    map[string]any{"total": state.PoolTotal, "reserve": state.Reserve},
		"members": app.SortedMembers(state), "tables": tables,
		"ledger": state.Ledger,
	})
}

func (s *Server) authConfig(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"mode": "passcode"})
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var input struct {
		UserID   string `json:"user_id"`
		Passcode string `json:"passcode"`
	}
	if !decode(w, r, &input) {
		return
	}
	if !s.store.Authenticate(input.UserID, input.Passcode) {
		time.Sleep(250 * time.Millisecond)
		writeError(w, http.StatusUnauthorized, errors.New("成员或口令不正确"))
		return
	}
	s.setSession(w, r, input.UserID, time.Now().Add(12*time.Hour))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) register(w http.ResponseWriter, r *http.Request) {
	var input struct {
		UserID   string `json:"user_id"`
		Passcode string `json:"passcode"`
	}
	if !decode(w, r, &input) {
		return
	}
	userID, err := s.store.RegisterMember(input.UserID, input.Passcode)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	s.setSession(w, r, userID, time.Now().Add(12*time.Hour))
	s.broadcastAll()
	writeJSON(w, http.StatusCreated, map[string]any{"ok": true})
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	s.setSession(w, r, "", time.Unix(0, 0))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) adminSetPasscode(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	var input struct {
		UserID   string `json:"user_id"`
		Passcode string `json:"passcode"`
	}
	if !decode(w, r, &input) {
		return
	}
	if err := s.store.SetPasscode(input.UserID, input.Passcode); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) health(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
}

func (s *Server) adminAddMember(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	var input struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if !decode(w, r, &input) {
		return
	}
	member, err := s.store.AddMember(input.ID, input.Name)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	s.broadcastAll()
	writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "member": member})
}

func (s *Server) adminRemoveMember(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	if err := s.store.RemoveMember(r.PathValue("id")); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	s.broadcastAll()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) adminRemoveTable(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	if err := s.store.RemoveTable(r.PathValue("id")); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	s.broadcastAll()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) adminCreateTable(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	var input struct {
		Name       string `json:"name"`
		SmallBlind int64  `json:"small_blind"`
		BigBlind   int64  `json:"big_blind"`
	}
	if !decode(w, r, &input) {
		return
	}
	table, err := s.store.CreateTable(input.Name, input.SmallBlind, input.BigBlind)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	s.broadcastAll()
	writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "table_id": table.ID})
}

func (s *Server) bootstrap(w http.ResponseWriter, r *http.Request) {
	userID := s.identity(r)
	if userID == "" {
		writeError(w, http.StatusUnauthorized, errors.New("请先登录"))
		return
	}
	state := s.store.Snapshot()
	tableIDs := make([]string, 0, len(state.Tables))
	for id := range state.Tables {
		tableIDs = append(tableIDs, id)
	}
	sort.Slice(tableIDs, func(i, j int) bool {
		left, right := state.Tables[tableIDs[i]], state.Tables[tableIDs[j]]
		if left.Name == right.Name {
			return left.ID < right.ID
		}
		return left.Name < right.Name
	})
	tables := make([]any, 0, len(tableIDs))
	for _, id := range tableIDs {
		view, _ := s.store.TableView(id, userID)
		tables = append(tables, view)
	}
	member, _ := s.store.Member(userID)
	var inPlay int64
	for _, table := range state.Tables {
		for _, seat := range table.Seats {
			if seat != nil && seat.UserID == userID {
				inPlay += seat.Stack + seat.TotalBet
			}
		}
	}
	type memberProfile struct {
		ID     string `json:"id"`
		Name   string `json:"name"`
		Chips  int64  `json:"chips"`
		InPlay int64  `json:"in_play"`
	}
	// Members only ever see their own profile. Team pool totals and the team
	// roster are administrator-only data and are served by /api/admin/state.
	writeJSON(w, http.StatusOK, map[string]any{
		"me":     memberProfile{ID: member.ID, Name: member.Name, Chips: member.Available, InPlay: inPlay},
		"tables": tables,
	})
}

func (s *Server) adminAllocate(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	var input struct {
		UserID string `json:"user_id"`
		Amount int64  `json:"amount"`
	}
	if !decode(w, r, &input) {
		return
	}
	if err := s.store.Allocate(input.UserID, input.Amount); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	s.broadcastAll()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// join seats the calling member at a room. Neither the seat nor the buy-in is
// part of the request: the room decides both.
func (s *Server) join(w http.ResponseWriter, r *http.Request) {
	userID := s.identity(r)
	if userID == "" {
		writeError(w, http.StatusUnauthorized, errors.New("请选择团队成员"))
		return
	}
	if err := s.store.Join(r.PathValue("id"), userID); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	s.broadcastAll()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) leave(w http.ResponseWriter, r *http.Request) {
	if err := s.store.Leave(r.PathValue("id"), s.identity(r)); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	s.broadcastAll()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) prepare(w http.ResponseWriter, r *http.Request) {
	userID := s.identity(r)
	if userID == "" {
		writeError(w, http.StatusUnauthorized, errors.New("请选择团队成员"))
		return
	}
	if err := s.store.Prepare(r.PathValue("id"), userID, time.Now()); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	s.broadcastAll()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// reveal lets the winner of the settled hand decide whether the table may see
// the winning cards.
func (s *Server) reveal(w http.ResponseWriter, r *http.Request) {
	userID := s.identity(r)
	if userID == "" {
		writeError(w, http.StatusUnauthorized, errors.New("请选择团队成员"))
		return
	}
	var input struct {
		Show bool `json:"show"`
	}
	if !decode(w, r, &input) {
		return
	}
	if err := s.store.Reveal(r.PathValue("id"), userID, input.Show); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	s.broadcastAll()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// dismiss records that a member closed the settlement overlay, so the
// member can return to the table.
func (s *Server) dismiss(w http.ResponseWriter, r *http.Request) {
	userID := s.identity(r)
	if userID == "" {
		writeError(w, http.StatusUnauthorized, errors.New("请选择团队成员"))
		return
	}
	if err := s.store.Dismiss(r.PathValue("id"), userID); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	s.broadcastAll()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// settlementLoop deals the next hand once a room's settlement is done and
// folds the hand of anyone who lets the turn clock run out, so neither an open
// overlay nor an idle player can stall a table.
func (s *Server) settlementLoop() {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for range ticker.C {
		now := time.Now()
		started, err := s.store.AutoStartTables(now)
		if err != nil {
			s.log.Error("deal next hand", "error", err)
		}
		folded, foldErr := s.store.AutoFoldExpired(now)
		if foldErr != nil {
			s.log.Error("fold expired turn", "error", foldErr)
		}
		if len(started) > 0 || len(folded) > 0 {
			s.broadcastAll()
		}
	}
}

func (s *Server) act(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Action string `json:"action"`
		Amount int64  `json:"amount"`
	}
	if !decode(w, r, &input) {
		return
	}
	if err := s.store.Act(r.PathValue("id"), s.identity(r), input.Action, input.Amount); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	s.broadcastAll()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	userID := s.identity(r)
	if userID == "" {
		writeError(w, http.StatusUnauthorized, errors.New("请选择团队成员"))
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, errors.New("实时推送不可用"))
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
	client := &eventClient{userID: userID, updates: make(chan struct{}, 1)}
	s.hub.add(client)
	defer s.hub.remove(client)
	_, _ = fmt.Fprint(w, "event: ready\ndata: {}\n\n")
	flusher.Flush()
	keepalive := time.NewTicker(20 * time.Second)
	defer keepalive.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-client.updates:
			_, _ = fmt.Fprint(w, "event: tables\ndata: {}\n\n")
			flusher.Flush()
		case <-keepalive.C:
			_, _ = fmt.Fprint(w, ": keepalive\n\n")
			flusher.Flush()
		}
	}
}

func (s *Server) broadcastAll() {
	for _, client := range s.hub.snapshot() {
		client.notify()
	}
}

func (s *Server) requireAdmin(w http.ResponseWriter, r *http.Request) bool {
	if !s.isAdmin(r) {
		writeError(w, http.StatusUnauthorized, errors.New("管理员口令无效"))
		return false
	}
	return true
}

func (s *Server) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "same-origin")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self'; script-src 'self'; connect-src 'self' ws: wss:; img-src 'self' data:")
		start := time.Now()
		next.ServeHTTP(w, r)
		if strings.HasPrefix(r.URL.Path, "/api/") {
			s.log.Info("request", "method", r.Method, "path", r.URL.Path, "duration", time.Since(start))
		}
	})
}

func (s *Server) identity(r *http.Request) string {
	cookie, err := r.Cookie("ai_poker_session")
	if err != nil {
		return ""
	}
	parts := strings.Split(cookie.Value, ".")
	if len(parts) != 4 {
		return ""
	}
	payload := parts[0] + "." + parts[1] + "." + parts[2]
	want := s.sign(payload)
	got, err := base64.RawURLEncoding.DecodeString(parts[3])
	if err != nil || !hmac.Equal(got, want) {
		return ""
	}
	expires, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil || time.Now().Unix() >= expires {
		return ""
	}
	userID, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return ""
	}
	if _, ok := s.store.Member(string(userID)); !ok {
		return ""
	}
	marker := s.store.AuthMarker(string(userID))
	if marker == "" || !hmac.Equal([]byte(parts[1]), []byte(marker)) {
		return ""
	}
	return string(userID)
}

func (s *Server) setSession(w http.ResponseWriter, r *http.Request, userID string, expires time.Time) {
	value := ""
	maxAge := -1
	if userID != "" {
		if marker := s.store.AuthMarker(userID); marker != "" {
			encodedID := base64.RawURLEncoding.EncodeToString([]byte(userID))
			payload := encodedID + "." + marker + "." + strconv.FormatInt(expires.Unix(), 10)
			value = payload + "." + base64.RawURLEncoding.EncodeToString(s.sign(payload))
			maxAge = int(time.Until(expires).Seconds())
		}
	}
	http.SetCookie(w, &http.Cookie{
		Name: "ai_poker_session", Value: value, Path: "/", Expires: expires,
		MaxAge: maxAge, HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteStrictMode,
	})
}

func (s *Server) sign(payload string) []byte {
	mac := hmac.New(sha256.New, s.sessionKey)
	_, _ = mac.Write([]byte(payload))
	return mac.Sum(nil)
}

func (s *Server) isAdmin(r *http.Request) bool {
	cookie, err := r.Cookie("ai_poker_admin")
	if err != nil {
		return false
	}
	parts := strings.Split(cookie.Value, ".")
	if len(parts) != 2 {
		return false
	}
	want := s.sign("admin." + parts[0])
	got, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || !hmac.Equal(got, want) {
		return false
	}
	expires, err := strconv.ParseInt(parts[0], 10, 64)
	return err == nil && time.Now().Unix() < expires
}

func (s *Server) setAdminSession(w http.ResponseWriter, r *http.Request, expires time.Time) {
	value := ""
	maxAge := -1
	if expires.After(time.Now()) {
		expiresText := strconv.FormatInt(expires.Unix(), 10)
		value = expiresText + "." + base64.RawURLEncoding.EncodeToString(s.sign("admin."+expiresText))
		maxAge = int(time.Until(expires).Seconds())
	}
	http.SetCookie(w, &http.Cookie{
		Name: "ai_poker_admin", Value: value, Path: "/", Expires: expires,
		MaxAge: maxAge, HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteStrictMode,
	})
}

func decode(w http.ResponseWriter, r *http.Request, target any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 32<<10)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Errorf("请求格式错误: %w", err))
		return false
	}
	return true
}

func writeError(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]any{"ok": false, "error": err.Error()})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

type eventClient struct {
	userID  string
	updates chan struct{}
}

func (c *eventClient) notify() {
	select {
	case c.updates <- struct{}{}:
	default:
	}
}

type hub struct {
	mu      sync.RWMutex
	clients map[*eventClient]struct{}
}

func newHub() *hub { return &hub{clients: map[*eventClient]struct{}{}} }
func (h *hub) add(c *eventClient) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.clients[c] = struct{}{}
}
func (h *hub) remove(c *eventClient) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.clients, c)
}
func (h *hub) snapshot() []*eventClient {
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := make([]*eventClient, 0, len(h.clients))
	for client := range h.clients {
		out = append(out, client)
	}
	return out
}

func ParseInt64(value string, fallback int64) int64 {
	n, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		return fallback
	}
	return n
}

func Shutdown(ctx context.Context, server *http.Server) error { return server.Shutdown(ctx) }
