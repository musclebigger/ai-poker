package app

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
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
)

type Member struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	OneAPIUserID int    `json:"one_api_user_id"`
	Available    int64  `json:"available"`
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

type Redemption struct {
	ID           string    `json:"id"`
	UserID       string    `json:"user_id"`
	OneAPIUserID int       `json:"one_api_user_id"`
	Amount       int64     `json:"amount"`
	Status       string    `json:"status"`
	Message      string    `json:"message,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
	CompletedAt  time.Time `json:"completed_at,omitempty"`
}

type Credential struct {
	Salt string `json:"salt"`
	Hash string `json:"hash"`
}

type State struct {
	PoolTotal   int64                  `json:"pool_total"`
	Reserve     int64                  `json:"reserve"`
	Issued      int64                  `json:"issued"`
	Members     map[string]*Member     `json:"members"`
	Tables      map[string]*game.Table `json:"tables"`
	Ledger      []LedgerEntry          `json:"ledger"`
	Redemptions map[string]*Redemption `json:"redemptions"`
	Credentials map[string]Credential  `json:"credentials,omitempty"`
}

type Store struct {
	mu   sync.RWMutex
	path string
	data State
}

func OpenStore(dataDir string, poolTotal int64, memberNames []string) (*Store, error) {
	if poolTotal <= 0 {
		return nil, errors.New("POKER_TEAM_POOL must be positive")
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, err
	}
	s := &Store{path: filepath.Join(dataDir, "state.json")}
	content, err := os.ReadFile(s.path)
	if err == nil {
		if err := json.Unmarshal(content, &s.data); err != nil {
			return nil, fmt.Errorf("load state: %w", err)
		}
		if s.data.Credentials == nil {
			s.data.Credentials = map[string]Credential{}
		}
		return s, s.validateLocked()
	}
	if !os.IsNotExist(err) {
		return nil, err
	}
	s.data = State{
		PoolTotal: poolTotal, Reserve: poolTotal, Members: map[string]*Member{},
		Tables: map[string]*game.Table{}, Redemptions: map[string]*Redemption{}, Credentials: map[string]Credential{},
	}
	for _, name := range memberNames {
		if name == "" {
			continue
		}
		id := slug(name)
		s.data.Members[id] = &Member{ID: id, Name: name}
	}
	table, _ := game.NewTable("团队主桌", 500, 1000)
	s.data.Tables[table.ID] = table
	s.recordLocked("pool-created", "enterprise", "reserve", poolTotal, "initial team pool")
	return s, s.saveLocked()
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
		return errors.New("分配额度无效或团队储备不足")
	}
	s.data.Reserve -= amount
	member.Available += amount
	s.recordLocked("allocation", "reserve", userID, amount, "admin allocation")
	return s.commitLocked()
}

func (s *Store) AddMember(name string) (*Member, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, errors.New("成员名称不能为空")
	}
	id := slug(name)
	if _, exists := s.data.Members[id]; exists {
		return nil, errors.New("成员已经存在")
	}
	member := &Member{ID: id, Name: name}
	s.data.Members[id] = member
	s.recordLocked("member-created", "admin", id, 0, name)
	if err := s.commitLocked(); err != nil {
		return nil, err
	}
	copy := *member
	return &copy, nil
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

func (s *Store) BindOneAPI(userID string, oneAPIUserID int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	member := s.data.Members[userID]
	if member == nil || oneAPIUserID <= 0 {
		return errors.New("成员或 One API 用户 ID 无效")
	}
	for id, other := range s.data.Members {
		if id != userID && other.OneAPIUserID == oneAPIUserID {
			return errors.New("该 One API 用户已经绑定")
		}
	}
	member.OneAPIUserID = oneAPIUserID
	return s.commitLocked()
}

func (s *Store) SetPasscode(userID, passcode string) error {
	if len(passcode) < 8 || len(passcode) > 128 {
		return errors.New("成员口令长度必须为 8–128 个字符")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data.Members[userID] == nil {
		return errors.New("成员不存在")
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return err
	}
	hash := derivePasscode(passcode, salt)
	s.data.Credentials[userID] = Credential{
		Salt: base64.RawURLEncoding.EncodeToString(salt),
		Hash: base64.RawURLEncoding.EncodeToString(hash),
	}
	s.recordLocked("member-passcode-set", "admin", userID, 0, "credential updated")
	return s.commitLocked()
}

func (s *Store) Authenticate(userID, passcode string) bool {
	s.mu.RLock()
	credential, exists := s.data.Credentials[userID]
	s.mu.RUnlock()
	if !exists {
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

func (s *Store) Join(tableID, userID string, position int, buyIn int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	member, table := s.data.Members[userID], s.data.Tables[tableID]
	if member == nil || table == nil {
		return errors.New("成员或牌桌不存在")
	}
	if buyIn <= 0 || member.Available < buyIn {
		return errors.New("可用额度不足")
	}
	if err := table.Join(member.ID, member.Name, position, buyIn); err != nil {
		return err
	}
	member.Available -= buyIn
	s.recordLocked("table-buy-in", userID, tableID, buyIn, "seat buy-in")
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

func (s *Store) Start(tableID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	table := s.data.Tables[tableID]
	if table == nil {
		return errors.New("牌桌不存在")
	}
	if err := table.Start(); err != nil {
		return err
	}
	s.recordLocked("hand-started", tableID, tableID, 0, table.HandID)
	return s.commitLocked()
}

func (s *Store) Act(tableID, userID, action string, amount int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	table := s.data.Tables[tableID]
	if table == nil {
		return errors.New("牌桌不存在")
	}
	handID := table.HandID
	if err := table.Act(userID, action, amount); err != nil {
		return err
	}
	s.recordLocked("poker-action:"+action, userID, tableID, amount, handID)
	return s.commitLocked()
}

func (s *Store) BeginRedemption(userID string, amount int64) (*Redemption, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	member := s.data.Members[userID]
	if member == nil {
		return nil, errors.New("成员不存在")
	}
	if member.OneAPIUserID <= 0 {
		return nil, errors.New("请先绑定 One API 用户 ID")
	}
	if amount <= 0 || member.Available < amount {
		return nil, errors.New("可兑换额度不足")
	}
	order := &Redemption{
		ID: newID("redeem"), UserID: userID, OneAPIUserID: member.OneAPIUserID,
		Amount: amount, Status: "pending", CreatedAt: time.Now(),
	}
	member.Available -= amount
	s.data.Redemptions[order.ID] = order
	s.recordLocked("redemption-pending", userID, order.ID, amount, order.ID)
	if err := s.commitLocked(); err != nil {
		return nil, err
	}
	copy := *order
	return &copy, nil
}

func (s *Store) CompleteRedemption(orderID, status, message string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	order := s.data.Redemptions[orderID]
	if order == nil || order.Status != "pending" {
		return errors.New("兑换订单状态不可变更")
	}
	order.Message, order.CompletedAt = message, time.Now()
	switch status {
	case "issued", "simulated":
		order.Status = status
		s.data.Issued += order.Amount
		s.recordLocked("redemption-"+status, order.ID, "one-api", order.Amount, order.ID)
	case "rejected":
		order.Status = status
		s.data.Members[order.UserID].Available += order.Amount
		s.recordLocked("redemption-refund", order.ID, order.UserID, order.Amount, order.ID)
	case "needs_review":
		order.Status = status
	default:
		return errors.New("未知兑换状态")
	}
	return s.commitLocked()
}

func (s *Store) ResolveRedemption(orderID, resolution string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	order := s.data.Redemptions[orderID]
	if order == nil || order.Status != "needs_review" {
		return errors.New("订单不需要人工核对")
	}
	order.CompletedAt = time.Now()
	switch resolution {
	case "issued":
		order.Status = "issued"
		s.data.Issued += order.Amount
		s.recordLocked("redemption-resolved-issued", order.ID, "one-api", order.Amount, order.ID)
	case "refund":
		order.Status = "rejected"
		s.data.Members[order.UserID].Available += order.Amount
		s.recordLocked("redemption-resolved-refund", order.ID, order.UserID, order.Amount, order.ID)
	default:
		return errors.New("处理方式必须为 issued 或 refund")
	}
	return s.commitLocked()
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
	return table.ViewFor(userID), true
}

func (s *Store) conservationLocked() int64 {
	total := s.data.Reserve + s.data.Issued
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
	for _, order := range s.data.Redemptions {
		if order.Status == "pending" || order.Status == "needs_review" {
			total += order.Amount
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
		return fmt.Errorf("quota conservation violated: got %d, want %d", got, s.data.PoolTotal)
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
	content, err := json.MarshalIndent(s.data, "", "  ")
	if err != nil {
		return err
	}
	temp := s.path + ".tmp"
	if err := os.WriteFile(temp, content, 0o600); err != nil {
		return err
	}
	return os.Rename(temp, s.path)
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
