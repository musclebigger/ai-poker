package app

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"ai-poker/poker/internal/game"
	_ "modernc.org/sqlite"
)

type Member struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Available int64  `json:"available"`
}

type LedgerEntry struct {
	ID        string    `json:"id"`
	Kind      string    `json:"kind"`
	From      string    `json:"from"`
	To        string    `json:"to"`
	Amount    int64     `json:"amount"`
	Reference string    `json:"reference"`
	At        time.Time `json:"at"`
}

// legacyRedemption reads redemption orders written by earlier versions that
// could trade chips for provider quota. It exists only for migration: the
// amounts are folded back into member balances on load and never written again.
type legacyRedemption struct {
	UserID string `json:"user_id"`
	Amount int64  `json:"amount"`
	Status string `json:"status"`
}

type Credential struct {
	Salt string `json:"salt"`
	Hash string `json:"hash"`
}

type State struct {
	PoolTotal int64                  `json:"pool_total"`
	Reserve   int64                  `json:"reserve"`
	Members   map[string]*Member     `json:"members"`
	Tables    map[string]*game.Table `json:"tables"`
	Ledger    []LedgerEntry          `json:"ledger"`
	// Deprecated: only populated while reading a database written by a version
	// that supported quota redemption. Cleared before the state is saved.
	LegacyIssued      int64                        `json:"issued,omitempty"`
	LegacyRedemptions map[string]*legacyRedemption `json:"redemptions,omitempty"`

	Credentials map[string]Credential `json:"credentials,omitempty"`
}

type Store struct {
	mu     sync.RWMutex
	path   string // legacy JSON path, retained for one-time migration
	dbPath string
	db     *sql.DB
	data   State
}

func OpenStore(dataDir string, poolTotal int64) (*Store, error) {
	if poolTotal <= 0 {
		return nil, errors.New("POKER_TEAM_POOL must be positive")
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, err
	}
	s := &Store{path: filepath.Join(dataDir, "state.json"), dbPath: filepath.Join(dataDir, "poker.db")}
	db, err := sql.Open("sqlite", s.dbPath)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	s.db = db
	if err := s.initializeDatabase(); err != nil {
		_ = db.Close()
		return nil, err
	}
	loaded, err := s.loadDatabaseState()
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	if loaded {
		normalized := s.releaseDuplicateSeatsLocked()
		if s.foldLegacyRedemptionsLocked() {
			normalized = true
		}
		if normalized {
			if err := s.saveLocked(); err != nil {
				_ = db.Close()
				return nil, fmt.Errorf("persist room defaults: %w", err)
			}
		}
		if err := s.validateLocked(); err != nil {
			_ = db.Close()
			return nil, err
		}
		return s, nil
	}

	// One-time migration for installations created before SQLite persistence.
	content, legacyErr := os.ReadFile(s.path)
	if legacyErr == nil {
		if err := json.Unmarshal(content, &s.data); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("load legacy state: %w", err)
		}
		if s.data.Credentials == nil {
			s.data.Credentials = map[string]Credential{}
		}
		s.releaseDuplicateSeatsLocked()
		s.foldLegacyRedemptionsLocked()
		if err := s.validateLocked(); err != nil {
			_ = db.Close()
			return nil, err
		}
		if err := s.saveLocked(); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("migrate legacy state to sqlite: %w", err)
		}
		return s, nil
	}
	if !os.IsNotExist(legacyErr) {
		_ = db.Close()
		return nil, legacyErr
	}
	s.data = State{
		PoolTotal: poolTotal, Reserve: poolTotal, Members: map[string]*Member{},
		Tables: map[string]*game.Table{}, Credentials: map[string]Credential{},
	}
	// A fresh store starts with the pool untouched and nothing else: members
	// come from registration or the admin console, rooms from the admin
	// console. Defaults used to be seeded here, which meant every new
	// installation began with people nobody had invited and a room nobody had
	// configured.
	s.recordLocked("pool-created", "enterprise", "reserve", poolTotal, "initial team pool")
	if err := s.saveLocked(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) initializeDatabase() error {
	statements := []string{
		`PRAGMA journal_mode = WAL`,
		`PRAGMA busy_timeout = 5000`,
		`CREATE TABLE IF NOT EXISTS app_state (
			id INTEGER PRIMARY KEY CHECK (id = 1),
			state_json BLOB NOT NULL,
			updated_at TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS users (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			available INTEGER NOT NULL DEFAULT 0 CHECK (available >= 0),
			passcode_salt TEXT NOT NULL DEFAULT '',
			passcode_hash TEXT NOT NULL DEFAULT '',
			updated_at TEXT NOT NULL
		)`,
		// Databases created by versions that bound members to a quota provider
		// still carry this index; drop it so the column is fully retired.
		`DROP INDEX IF EXISTS users_one_api_id`,
	}
	for _, statement := range statements {
		if _, err := s.db.Exec(statement); err != nil {
			return fmt.Errorf("initialize sqlite: %w", err)
		}
	}
	return nil
}

func (s *Store) loadDatabaseState() (bool, error) {
	var content []byte
	err := s.db.QueryRow(`SELECT state_json FROM app_state WHERE id = 1`).Scan(&content)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read sqlite state: %w", err)
	}
	if err := json.Unmarshal(content, &s.data); err != nil {
		return false, fmt.Errorf("decode sqlite state: %w", err)
	}
	s.data.Credentials = map[string]Credential{}
	rows, err := s.db.Query(`SELECT id, name, available, passcode_salt, passcode_hash FROM users`)
	if err != nil {
		return false, fmt.Errorf("read sqlite users: %w", err)
	}
	defer rows.Close()
	seen := map[string]bool{}
	for rows.Next() {
		var member Member
		var credential Credential
		if err := rows.Scan(&member.ID, &member.Name, &member.Available, &credential.Salt, &credential.Hash); err != nil {
			return false, fmt.Errorf("decode sqlite user: %w", err)
		}
		seen[member.ID] = true
		s.data.Members[member.ID] = &member
		if credential.Salt != "" && credential.Hash != "" {
			s.data.Credentials[member.ID] = credential
		}
	}
	if err := rows.Err(); err != nil {
		return false, fmt.Errorf("iterate sqlite users: %w", err)
	}
	for id := range s.data.Members {
		if !seen[id] {
			delete(s.data.Members, id)
		}
	}
	return true, nil
}

func (s *Store) Close() error {
	if s.db == nil {
		return nil
	}
	return s.db.Close()
}

func (s *Store) Snapshot() State {
	s.mu.RLock()
	defer s.mu.RUnlock()
	content, _ := json.Marshal(s.data)
	var copy State
	_ = json.Unmarshal(content, &copy)
	return copy
}

func (s *Store) Allocate(userID string, amount int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	member := s.data.Members[userID]
	if member == nil {
		return errors.New("成员不存在")
	}
	if amount <= 0 || amount > s.data.Reserve {
		return errors.New("分配筹码无效或团队储备不足")
	}
	s.data.Reserve -= amount
	member.Available += amount
	s.recordLocked("allocation", "reserve", userID, amount, "admin allocation")
	return s.commitLocked()
}

func (s *Store) AddMember(accountID, name string) (*Member, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	accountID = strings.ToLower(strings.TrimSpace(accountID))
	name = strings.TrimSpace(name)
	if !validAccountID(accountID) {
		return nil, errors.New("登录账号必须为 2–32 位字母、数字、连字符或下划线")
	}
	if name == "" || len([]rune(name)) > 30 {
		return nil, errors.New("显示名称不能为空且最多 30 个字符")
	}
	if _, exists := s.data.Members[accountID]; exists {
		return nil, errors.New("登录账号已经存在")
	}
	member := &Member{ID: accountID, Name: name}
	s.data.Members[accountID] = member
	s.recordLocked("member-created", "admin", accountID, 0, name)
	if err := s.commitLocked(); err != nil {
		return nil, err
	}
	copy := *member
	return &copy, nil
}

// RemoveMember deletes a member account and returns any untouched chips to the
// team reserve. A seated member is rejected: the seat holds chips that must be
// cashed out before the account disappears.
func (s *Store) RemoveMember(userID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	member := s.data.Members[userID]
	if member == nil {
		return errors.New("成员不存在")
	}
	for _, table := range s.data.Tables {
		for _, seat := range table.Seats {
			if seat != nil && seat.UserID == userID {
				return fmt.Errorf("该成员正在牌桌「%s」就座，请先离桌", table.Name)
			}
		}
	}
	refund := member.Available
	s.data.Reserve += refund
	delete(s.data.Members, userID)
	delete(s.data.Credentials, userID)
	s.recordLocked("member-removed", userID, "reserve", refund, member.Name)
	return s.commitLocked()
}

func validAccountID(value string) bool {
	if len(value) < 2 || len(value) > 32 {
		return false
	}
	for _, r := range value {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' && r != '_' {
			return false
		}
	}
	return true
}

func (s *Store) CreateTable(name string, smallBlind, bigBlind int64) (*game.Table, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	table, err := game.NewTable(strings.TrimSpace(name), smallBlind, bigBlind)
	if err != nil {
		return nil, err
	}
	s.data.Tables[table.ID] = table
	s.recordLocked("table-created", "admin", table.ID, 0, table.Name)
	if err := s.commitLocked(); err != nil {
		return nil, err
	}
	return table, nil
}

// RegisterMember creates the member and their credentials in one transaction.
func (s *Store) RegisterMember(userID, passcode string) (string, error) {
	userID = strings.ToLower(strings.TrimSpace(userID))
	if !validAccountID(userID) {
		return "", errors.New("登录账号必须为 2–32 位字母、数字、连字符或下划线")
	}
	credential, err := newCredential(passcode)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data.Members[userID] != nil {
		return "", errors.New("登录账号已经存在")
	}
	ledger := s.data.Ledger
	s.data.Members[userID] = &Member{ID: userID, Name: userID}
	s.data.Credentials[userID] = credential
	s.recordLocked("member-created", userID, userID, 0, "self registration")
	if err := s.commitLocked(); err != nil {
		delete(s.data.Members, userID)
		delete(s.data.Credentials, userID)
		s.data.Ledger = ledger
		return "", err
	}
	return userID, nil
}

func newCredential(passcode string) (Credential, error) {
	if len(passcode) < 8 || len(passcode) > 128 {
		return Credential{}, errors.New("成员口令长度必须为 8–128 字节")
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return Credential{}, err
	}
	return Credential{
		Salt: base64.RawURLEncoding.EncodeToString(salt),
		Hash: base64.RawURLEncoding.EncodeToString(derivePasscode(passcode, salt)),
	}, nil
}

func (s *Store) SetPasscode(userID, passcode string) error {
	credential, err := newCredential(passcode)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data.Members[userID] == nil {
		return errors.New("成员不存在")
	}
	s.data.Credentials[userID] = credential
	s.recordLocked("member-passcode-set", "admin", userID, 0, "credential updated")
	return s.commitLocked()
}

func (s *Store) Authenticate(userID, passcode string) bool {
	var credential Credential
	if err := s.db.QueryRow(
		`SELECT passcode_salt, passcode_hash FROM users WHERE id = ?`, userID,
	).Scan(&credential.Salt, &credential.Hash); err != nil || credential.Salt == "" || credential.Hash == "" {
		return false
	}
	salt, err := base64.RawURLEncoding.DecodeString(credential.Salt)
	if err != nil {
		return false
	}
	want, err := base64.RawURLEncoding.DecodeString(credential.Hash)
	if err != nil {
		return false
	}
	got := derivePasscode(passcode, salt)
	return len(got) == len(want) && subtle.ConstantTimeCompare(got, want) == 1
}

// AuthMarker changes whenever the member passcode changes. Member session
// cookies bind to this marker so an administrator password reset also revokes
// every existing session for that account.
func (s *Store) AuthMarker(userID string) string {
	var passwordHash string
	if err := s.db.QueryRow(`SELECT passcode_hash FROM users WHERE id = ?`, userID).Scan(&passwordHash); err != nil || passwordHash == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(passwordHash))
	return base64.RawURLEncoding.EncodeToString(sum[:12])
}

// Join seats a member at a room. The member picks a room, never a seat, and
// brings their whole wallet to the table: there is no buy-in amount to
// configure, so every chip a member owns is in play once they sit down.
func (s *Store) Join(tableID, userID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	member, table := s.data.Members[userID], s.data.Tables[tableID]
	if member == nil || table == nil {
		return errors.New("成员或牌桌不存在")
	}
	for _, room := range s.data.Tables {
		for _, seat := range room.Seats {
			if seat != nil && seat.UserID == userID {
				return errors.New("你已经在一张牌桌上，请先离桌结算")
			}
		}
	}
	stack := member.Available
	if stack <= 0 {
		return errors.New("账户没有可用筹码，请先让管理员分配")
	}
	if _, err := table.Join(member.ID, member.Name, stack); err != nil {
		return err
	}
	member.Available = 0
	s.recordLocked("table-buy-in", userID, tableID, stack, "seat buy-in")
	return s.commitLocked()
}

// RemoveTable deletes a room. Members still seated are cashed out into their
// wallets first, so removing a room never destroys chips. A room in the middle
// of a hand is refused: the pot would have nobody to pay.
func (s *Store) RemoveTable(tableID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	table := s.data.Tables[tableID]
	if table == nil {
		return errors.New("牌桌不存在")
	}
	if table.Stage != game.StageWaiting {
		return errors.New("牌桌正在进行牌局，请等这一手结束后再删除")
	}
	for _, seat := range table.Seats {
		if seat == nil {
			continue
		}
		member := s.data.Members[seat.UserID]
		if member != nil {
			member.Available += seat.Stack
			s.recordLocked("table-cash-out", tableID, seat.UserID, seat.Stack, "table removed")
		}
		seat.Stack = 0
	}
	delete(s.data.Tables, tableID)
	s.recordLocked("table-removed", "admin", tableID, 0, table.Name)
	return s.commitLocked()
}

func (s *Store) Leave(tableID, userID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	member, table := s.data.Members[userID], s.data.Tables[tableID]
	if member == nil || table == nil {
		return errors.New("成员或牌桌不存在")
	}
	stack, err := table.Leave(userID)
	if err != nil {
		return err
	}
	member.Available += stack
	s.recordLocked("table-cash-out", tableID, userID, stack, "leave table")
	return s.commitLocked()
}

// Prepare updates readiness and deals immediately when everyone is ready.
func (s *Store) Prepare(tableID, userID string, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	table := s.data.Tables[tableID]
	if table == nil {
		return errors.New("牌桌不存在")
	}
	if err := table.Prepare(userID, now); err != nil {
		return err
	}
	if table.ReadyToStart(now) {
		if err := s.startLocked(table); err != nil {
			return err
		}
	}
	return s.commitLocked()
}

func (s *Store) Start(tableID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	table := s.data.Tables[tableID]
	if table == nil {
		return errors.New("牌桌不存在")
	}
	if err := s.startLocked(table); err != nil {
		return err
	}
	return s.commitLocked()
}

func (s *Store) startLocked(table *game.Table) error {
	if err := table.Start(); err != nil {
		return err
	}
	s.recordLocked("hand-started", table.ID, table.ID, 0, table.HandID)
	s.recordBustsLocked(table)
	return nil
}

// AutoFoldExpired folds the hand of every player whose turn clock ran out, so
// one member who walks away cannot freeze the table.
func (s *Store) AutoFoldExpired(now time.Time) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	folded := make([]string, 0)
	for id, table := range s.data.Tables {
		userID, ok := table.FoldExpired(now)
		if !ok {
			continue
		}
		s.recordLocked("timeout-fold", id, userID, 0, table.HandID)
		s.recordBustsLocked(table)
		folded = append(folded, id)
	}
	if len(folded) == 0 {
		return nil, nil
	}
	if err := s.commitLocked(); err != nil {
		return folded, err
	}
	return folded, nil
}

func (s *Store) Act(tableID, userID, action string, amount int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	table := s.data.Tables[tableID]
	if table == nil {
		return errors.New("牌桌不存在")
	}
	handID := table.HandID
	playing := table.Stage != game.StageWaiting
	if err := table.Act(userID, action, amount); err != nil {
		return err
	}
	s.recordLocked("poker-action:"+action, userID, tableID, amount, handID)
	if playing {
		s.recordBustsLocked(table)
	}
	return s.commitLocked()
}

// Reveal records a winner's decision about showing the winning hand.
func (s *Store) Reveal(tableID, userID string, show bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	table := s.data.Tables[tableID]
	if table == nil {
		return errors.New("牌桌不存在")
	}
	if err := table.Reveal(userID, show); err != nil {
		return err
	}
	s.recordLocked("hand-reveal", userID, tableID, 0, table.LastResult.HandID)
	return s.commitLocked()
}

// Dismiss records that a member closed the settlement overlay.
func (s *Store) Dismiss(tableID, userID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	table := s.data.Tables[tableID]
	if table == nil {
		return errors.New("牌桌不存在")
	}
	if err := table.Dismiss(userID); err != nil {
		return err
	}
	s.recordLocked("settlement-dismissed", userID, tableID, 0, table.LastResult.HandID)
	return s.commitLocked()
}

// AutoStartTables advances rooms whose readiness deadline passed. The
// returned IDs also include rooms where older duplicate seats were released.
func (s *Store) AutoStartTables(now time.Time) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	changed := s.releaseDuplicateSeatsLocked()
	var updated []string
	if changed {
		for id := range s.data.Tables {
			updated = append(updated, id)
		}
	}
	for id, table := range s.data.Tables {
		if table.ReadyToStart(now) && s.startLocked(table) == nil && !changed {
			updated = append(updated, id)
		}
	}
	if len(updated) == 0 {
		return nil, nil
	}
	return updated, s.commitLocked()
}

// Older installations could seat a member at several tables. Keep an active
// seat if possible and cash out duplicate waiting seats in stable order.
func (s *Store) releaseDuplicateSeatsLocked() bool {
	occupied := make(map[string]bool)
	var waiting []string
	for id, table := range s.data.Tables {
		if table.Stage == game.StageWaiting {
			waiting = append(waiting, id)
			continue
		}
		for _, seat := range table.Seats {
			if seat != nil {
				occupied[seat.UserID] = true
			}
		}
	}
	sort.Strings(waiting)
	changed := false
	for _, id := range waiting {
		table := s.data.Tables[id]
		for _, seat := range table.Seats {
			if seat == nil {
				continue
			}
			if !occupied[seat.UserID] {
				occupied[seat.UserID] = true
				continue
			}
			member := s.data.Members[seat.UserID]
			if member == nil {
				continue
			}
			stack, err := table.Leave(seat.UserID)
			if err != nil {
				continue
			}
			member.Available += stack
			s.recordLocked("table-cash-out", id, seat.UserID, stack, "duplicate seat")
			changed = true
		}
	}
	return changed
}

// recordBustsLocked writes one ledger entry per seat released at settlement.
// A busted seat moves nothing back to the wallet, but the ledger still records
// that the buy-in was lost and which hand ended the member's stack.
func (s *Store) recordBustsLocked(table *game.Table) {
	if table.LastResult == nil {
		return
	}
	for _, userID := range table.LastResult.BustedIDs {
		s.recordLocked("table-bust", table.ID, userID, 0, table.LastResult.HandID)
	}
}

func (s *Store) Member(userID string) (*Member, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	member, ok := s.data.Members[userID]
	if !ok {
		return nil, false
	}
	copy := *member
	return &copy, true
}

func (s *Store) TableView(tableID, userID string) (game.TableView, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	table, ok := s.data.Tables[tableID]
	if !ok {
		return game.TableView{}, false
	}
	view := table.ViewFor(userID)
	if view.LastResult != nil {
		names := map[string]string{}
		for _, pot := range view.LastResult.Pots {
			for _, id := range pot.WinnerIDs {
				if member := s.data.Members[id]; member != nil {
					names[id] = member.Name
				}
			}
		}
		if len(names) > 0 {
			view.WinnerNames = names
		}
	}
	return view, true
}

// normalizeTablesLocked backfills per-room settings that saves created before
// they existed. Buy-ins were removed from the game, so there is nothing left to
// backfill per room; the hook stays for future room-level defaults.

// foldLegacyRedemptionsLocked retires the quota-redemption economy. Chips held
// in an unfinished order were deducted from the wallet when the order was
// created, so they are handed back; quota already issued is returned to the
// reserve. The total is unchanged, which keeps the conservation invariant true
// across the upgrade.
func (s *Store) foldLegacyRedemptionsLocked() bool {
	if s.data.LegacyIssued == 0 && len(s.data.LegacyRedemptions) == 0 {
		return false
	}
	s.data.Reserve += s.data.LegacyIssued
	for _, order := range s.data.LegacyRedemptions {
		switch order.Status {
		case "pending", "processing", "needs_review":
			if member := s.data.Members[order.UserID]; member != nil {
				member.Available += order.Amount
			} else {
				s.data.Reserve += order.Amount
			}
			s.recordLocked("redemption-retired", "legacy", order.UserID, order.Amount, "chips returned after redemption was removed")
		}
		// Settled orders are already accounted for by LegacyIssued, which is
		// the sum of everything that left the game as quota.
	}
	s.data.LegacyIssued = 0
	s.data.LegacyRedemptions = nil
	return true
}

func (s *Store) conservationLocked() int64 {
	total := s.data.Reserve
	for _, member := range s.data.Members {
		total += member.Available
	}
	for _, table := range s.data.Tables {
		for _, seat := range table.Seats {
			if seat != nil {
				total += seat.Stack + seat.TotalBet
			}
		}
	}
	return total
}

func (s *Store) commitLocked() error {
	if err := s.validateLocked(); err != nil {
		return err
	}
	return s.saveLocked()
}

func (s *Store) validateLocked() error {
	if got := s.conservationLocked(); got != s.data.PoolTotal {
		return fmt.Errorf("chip conservation violated: got %d, want %d", got, s.data.PoolTotal)
	}
	return nil
}

func (s *Store) recordLocked(kind, from, to string, amount int64, reference string) {
	s.data.Ledger = append(s.data.Ledger, LedgerEntry{
		ID: newID("ledger"), Kind: kind, From: from, To: to, Amount: amount,
		Reference: reference, At: time.Now(),
	})
	if len(s.data.Ledger) > 2000 {
		s.data.Ledger = s.data.Ledger[len(s.data.Ledger)-2000:]
	}
}

func (s *Store) saveLocked() error {
	stateCopy := s.data
	stateCopy.Credentials = nil // credentials live only in the normalized users table
	stateCopy.LegacyIssued = 0  // retired economy, folded on load at most once
	stateCopy.LegacyRedemptions = nil
	content, err := json.Marshal(stateCopy)
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("begin sqlite transaction: %w", err)
	}
	defer tx.Rollback()
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := tx.Exec(`INSERT INTO app_state(id, state_json, updated_at) VALUES(1, ?, ?)
		ON CONFLICT(id) DO UPDATE SET state_json = excluded.state_json, updated_at = excluded.updated_at`, content, now); err != nil {
		return fmt.Errorf("write sqlite state: %w", err)
	}
	if _, err := tx.Exec(`DELETE FROM users`); err != nil {
		return fmt.Errorf("refresh sqlite users: %w", err)
	}
	statement, err := tx.Prepare(`INSERT INTO users(id, name, available, passcode_salt, passcode_hash, updated_at)
		VALUES(?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return fmt.Errorf("prepare sqlite user: %w", err)
	}
	defer statement.Close()
	for _, member := range s.data.Members {
		credential := s.data.Credentials[member.ID]
		if _, err := statement.Exec(member.ID, member.Name, member.Available, credential.Salt, credential.Hash, now); err != nil {
			return fmt.Errorf("write sqlite user %s: %w", member.ID, err)
		}
	}
	if err := statement.Close(); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit sqlite transaction: %w", err)
	}
	return nil
}

func SortedMembers(state State) []*Member {
	members := make([]*Member, 0, len(state.Members))
	for _, member := range state.Members {
		members = append(members, member)
	}
	sort.Slice(members, func(i, j int) bool { return members[i].Name < members[j].Name })
	return members
}

func slug(value string) string {
	out := make([]rune, 0, len(value))
	for _, r := range value {
		if r >= 'A' && r <= 'Z' {
			r += 'a' - 'A'
		}
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			out = append(out, r)
		}
	}
	if len(out) == 0 {
		return newID("member")
	}
	return string(out)
}

func newID(prefix string) string {
	return fmt.Sprintf("%s_%d", prefix, time.Now().UnixNano())
}

func derivePasscode(passcode string, salt []byte) []byte {
	current := append(append([]byte{}, salt...), []byte(passcode)...)
	sum := sha256.Sum256(current)
	for i := 0; i < 75_000; i++ {
		block := make([]byte, 0, len(sum)+len(salt))
		block = append(block, sum[:]...)
		block = append(block, salt...)
		sum = sha256.Sum256(block)
	}
	return sum[:]
}
