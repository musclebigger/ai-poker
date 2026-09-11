package httpapi

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"ai-poker/poker/internal/app"
	"ai-poker/poker/internal/oneapi"
)

//go:embed web/*
var webFiles embed.FS

type Server struct {
	store       *app.Store
	oneAPI      *oneapi.Client
	adminSecret string
	authMode    string
	sessionKey  []byte
	hub         *hub
	log         *slog.Logger
}

type Config struct {
	AdminSecret   string
	AuthMode      string
	SessionSecret string
}

func New(store *app.Store, oneAPI *oneapi.Client, config Config, logger *slog.Logger) http.Handler {
	s := &Server{
		store: store, oneAPI: oneAPI, adminSecret: config.AdminSecret,
		authMode: config.AuthMode, sessionKey: []byte(config.SessionSecret), hub: newHub(), log: logger,
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.health)
	mux.HandleFunc("GET /api/auth/config", s.authConfig)
	mux.HandleFunc("POST /api/auth/login", s.login)
	mux.HandleFunc("POST /api/auth/logout", s.logout)
	mux.HandleFunc("GET /api/bootstrap", s.bootstrap)
	mux.HandleFunc("POST /api/admin/login", s.adminLogin)
	mux.HandleFunc("POST /api/admin/logout", s.adminLogout)
	mux.HandleFunc("GET /api/admin/state", s.adminState)
	mux.HandleFunc("POST /api/admin/members", s.adminAddMember)
	mux.HandleFunc("POST /api/admin/tables", s.adminCreateTable)
	mux.HandleFunc("POST /api/admin/passcode", s.adminSetPasscode)
	mux.HandleFunc("POST /api/admin/allocate", s.adminAllocate)
	mux.HandleFunc("POST /api/admin/bind-one-api", s.adminBindOneAPI)
	mux.HandleFunc("POST /api/admin/redemptions/{id}/resolve", s.adminResolveRedemption)
	mux.HandleFunc("POST /api/tables/{id}/join", s.join)
	mux.HandleFunc("POST /api/tables/{id}/leave", s.leave)
	mux.HandleFunc("POST /api/tables/{id}/start", s.start)
	mux.HandleFunc("POST /api/tables/{id}/actions", s.act)
	mux.HandleFunc("POST /api/redemptions", s.redeem)
	mux.HandleFunc("GET /events", s.events)
	assets, _ := fs.Sub(webFiles, "web")
	mux.Handle("/", http.FileServer(http.FS(assets)))
	return s.middleware(mux)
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
		"pool":    map[string]any{"total": state.PoolTotal, "reserve": state.Reserve, "issued": state.Issued},
		"members": app.SortedMembers(state), "tables": tables,
		"ledger": state.Ledger, "redemptions": state.Redemptions,
	})
}

func (s *Server) authConfig(w http.ResponseWriter, _ *http.Request) {
	state := s.store.Snapshot()
	type publicMember struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	members := make([]publicMember, 0, len(state.Members))
	for _, member := range app.SortedMembers(state) {
		members = append(members, publicMember{ID: member.ID, Name: member.Name})
	}
	writeJSON(w, http.StatusOK, map[string]any{"mode": s.authMode, "members": members})
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	if s.authMode != "passcode" {
		writeError(w, http.StatusBadRequest, errors.New("当前未启用口令登录"))
		return
	}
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

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	status, oneAPIStatus, code := "ok", "not_configured", http.StatusOK
	if s.oneAPI.Configured() {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if err := s.oneAPI.Health(ctx); err != nil {
			status, oneAPIStatus, code = "degraded", err.Error(), http.StatusServiceUnavailable
		} else {
			oneAPIStatus = "ok"
		}
	}
	writeJSON(w, code, map[string]any{"status": status, "one_api": oneAPIStatus})
}

func (s *Server) adminAddMember(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	var input struct {
		Name string `json:"name"`
	}
	if !decode(w, r, &input) {
		return
	}
	member, err := s.store.AddMember(input.Name)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	s.broadcastAll()
	writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "member": member})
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
	pending := int64(0)
	redemptions := make([]*app.Redemption, 0, len(state.Redemptions))
	for _, order := range state.Redemptions {
		if order.Status == "pending" || order.Status == "needs_review" {
			pending += order.Amount
		}
		if order.UserID == userID {
			redemptions = append(redemptions, order)
		}
	}
	member, _ := s.store.Member(userID)
	type teamMember struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	members := make([]teamMember, 0, len(state.Members))
	for _, item := range app.SortedMembers(state) {
		members = append(members, teamMember{ID: item.ID, Name: item.Name})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"pool": map[string]any{"total": state.PoolTotal, "reserve": state.Reserve, "issued": state.Issued, "pending": pending},
		"me":   member, "members": members, "tables": tables, "redemptions": redemptions,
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

func (s *Server) adminBindOneAPI(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	var input struct {
		UserID       string `json:"user_id"`
		OneAPIUserID int    `json:"one_api_user_id"`
	}
	if !decode(w, r, &input) {
		return
	}
	if s.oneAPI.Configured() {
		ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
		defer cancel()
		if _, err := s.oneAPI.LookupUser(ctx, input.OneAPIUserID); err != nil {
			writeError(w, http.StatusBadRequest, fmt.Errorf("无法验证 One API 用户: %w", err))
			return
		}
	}
	if err := s.store.BindOneAPI(input.UserID, input.OneAPIUserID); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	s.broadcastAll()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) adminResolveRedemption(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	var input struct {
		Resolution string `json:"resolution"`
	}
	if !decode(w, r, &input) {
		return
	}
	if err := s.store.ResolveRedemption(r.PathValue("id"), input.Resolution); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	s.broadcastAll()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) join(w http.ResponseWriter, r *http.Request) {
	userID := s.identity(r)
	if userID == "" {
		writeError(w, http.StatusUnauthorized, errors.New("请选择团队成员"))
		return
	}
	var input struct {
		Position int   `json:"position"`
		BuyIn    int64 `json:"buy_in"`
	}
	if !decode(w, r, &input) {
		return
	}
	if err := s.store.Join(r.PathValue("id"), userID, input.Position, input.BuyIn); err != nil {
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

func (s *Server) start(w http.ResponseWriter, r *http.Request) {
	if s.identity(r) == "" {
		writeError(w, http.StatusUnauthorized, errors.New("请选择团队成员"))
		return
	}
	if err := s.store.Start(r.PathValue("id")); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	s.broadcastAll()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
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

func (s *Server) redeem(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Amount int64 `json:"amount"`
	}
	if !decode(w, r, &input) {
		return
	}
	order, err := s.store.BeginRedemption(s.identity(r), input.Amount)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	result := s.oneAPI.Issue(r.Context(), order.OneAPIUserID, order.Amount, order.ID)
	if err := s.store.CompleteRedemption(order.ID, result.Status, result.Message); err != nil {
		s.log.Error("complete redemption", "order", order.ID, "error", err)
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	s.broadcastAll()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "order_id": order.ID, "status": result.Status, "message": result.Message})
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
	if s.authMode != "passcode" {
		if value := r.Header.Get("X-User-ID"); value != "" {
			return value
		}
		return r.URL.Query().Get("user")
	}
	cookie, err := r.Cookie("ai_poker_session")
	if err != nil {
		return ""
	}
	parts := strings.Split(cookie.Value, ".")
	if len(parts) != 3 {
		return ""
	}
	payload := parts[0] + "." + parts[1]
	want := s.sign(payload)
	got, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || !hmac.Equal(got, want) {
		return ""
	}
	expires, err := strconv.ParseInt(parts[1], 10, 64)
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
	return string(userID)
}

func (s *Server) setSession(w http.ResponseWriter, r *http.Request, userID string, expires time.Time) {
	value := ""
	maxAge := -1
	if userID != "" {
		encodedID := base64.RawURLEncoding.EncodeToString([]byte(userID))
		payload := encodedID + "." + strconv.FormatInt(expires.Unix(), 10)
		value = payload + "." + base64.RawURLEncoding.EncodeToString(s.sign(payload))
		maxAge = int(time.Until(expires).Seconds())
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
	if s.adminSecret != "" && r.Header.Get("X-Admin-Secret") == s.adminSecret {
		return true
	}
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
