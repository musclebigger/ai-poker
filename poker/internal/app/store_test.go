package app

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"ai-poker/poker/internal/game"
)

// openTestStore builds a store the way production does — an empty installation —
// and then adds the members the test needs, since accounts are never seeded.
func openTestStore(t *testing.T, dir string, pool int64, members []string) *Store {
	t.Helper()
	store, err := OpenStore(dir, pool)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	for _, name := range members {
		if _, err := store.RegisterMember(name, "test-passcode"); err != nil {
			t.Fatal(err)
		}
	}
	// Production starts with no rooms either; tests that need one get exactly
	// one, and a reloaded store keeps whatever it already had.
	if len(store.Snapshot().Tables) == 0 {
		if _, err := store.CreateTable("测试桌", 50, 100); err != nil {
			t.Fatal(err)
		}
	}
	return store
}

func TestStorePersistsAndConservesPool(t *testing.T) {
	dir := t.TempDir()
	store := openTestStore(t, dir, 100_000, []string{"alice", "bob"})
	if err := store.Allocate("alice", 40_000); err != nil {
		t.Fatal(err)
	}
	if err := store.Allocate("bob", 40_000); err != nil {
		t.Fatal(err)
	}
	state := store.Snapshot()
	var tableID string
	for id := range state.Tables {
		tableID = id
	}
	if err := store.Join(tableID, "alice"); err != nil {
		t.Fatal(err)
	}
	if err := store.Join(tableID, "bob"); err != nil {
		t.Fatal(err)
	}

	reloaded := openTestStore(t, dir, 999, nil)
	got := reloaded.Snapshot()
	if got.PoolTotal != 100_000 || got.Members["alice"].Available != 0 {
		t.Fatalf("wrong persisted state: %#v", got)
	}
	for _, table := range got.Tables {
		for _, seat := range table.Seats {
			if seat != nil && seat.UserID == "alice" && seat.Stack != 40_000 {
				t.Fatalf("persisted stack: %d, want 40000", seat.Stack)
			}
		}
	}
}

func TestPasscodeAuthentication(t *testing.T) {
	store := openTestStore(t, t.TempDir(), 100_000, []string{"alice"})
	if err := store.SetPasscode("alice", "correct-horse"); err != nil {
		t.Fatal(err)
	}
	if !store.Authenticate("alice", "correct-horse") {
		t.Fatal("valid passcode was rejected")
	}
	if store.Authenticate("alice", "wrong-passcode") {
		t.Fatal("invalid passcode was accepted")
	}
	reloaded := openTestStore(t, store.path[:len(store.path)-len("state.json")], 100_000, nil)
	if !reloaded.Authenticate("alice", "correct-horse") {
		t.Fatal("persisted credential could not authenticate")
	}
}

func TestAdminCanAddMemberAndTable(t *testing.T) {
	store := openTestStore(t, t.TempDir(), 100_000, []string{"alice"})
	member, err := store.AddMember("eve", "Eve")
	if err != nil || member.ID != "eve" {
		t.Fatalf("add member: member=%#v err=%v", member, err)
	}
	if _, err := store.AddMember("eve", "Eve Again"); err == nil {
		t.Fatal("duplicate member should fail")
	}
	if _, err := store.AddMember("中文账号", "测试"); err == nil {
		t.Fatal("non-portable login account should fail")
	}
	table, err := store.CreateTable("午间桌", 100, 200)
	if err != nil || table.BigBlind != 200 {
		t.Fatalf("create table: table=%#v err=%v", table, err)
	}
}

func TestRemoveMemberReturnsBalanceToReserve(t *testing.T) {
	dir := t.TempDir()
	store := openTestStore(t, dir, 100_000, []string{"alice", "bob"})
	if err := store.Allocate("alice", 30_000); err != nil {
		t.Fatal(err)
	}
	if err := store.SetPasscode("alice", "correct-horse"); err != nil {
		t.Fatal(err)
	}
	before := store.Snapshot()
	if err := store.RemoveMember("alice"); err != nil {
		t.Fatal(err)
	}
	after := store.Snapshot()
	if _, ok := after.Members["alice"]; ok {
		t.Fatal("removed member is still in state")
	}
	if _, ok := after.Credentials["alice"]; ok {
		t.Fatal("removed member credential is still in state")
	}
	if after.Reserve != before.Reserve+30_000 {
		t.Fatalf("balance was not returned to reserve: reserve=%d want=%d", after.Reserve, before.Reserve+30_000)
	}
	if store.Authenticate("alice", "correct-horse") {
		t.Fatal("removed member can still authenticate")
	}
	if _, ok := store.Member("alice"); ok {
		t.Fatal("removed member is still readable")
	}
	if _, ok := store.Member("bob"); !ok {
		t.Fatal("unrelated member was removed")
	}

	reloaded := openTestStore(t, dir, 999, nil)
	persisted := reloaded.Snapshot()
	if _, ok := persisted.Members["alice"]; ok {
		t.Fatal("removal was not persisted")
	}
	if persisted.Reserve != before.Reserve+30_000 {
		t.Fatalf("persisted reserve=%d want=%d", persisted.Reserve, before.Reserve+30_000)
	}
	if reloaded.Authenticate("alice", "correct-horse") {
		t.Fatal("persisted credential of removed member still authenticates")
	}
}

func TestRemoveMemberRejectsSeatedMember(t *testing.T) {
	store := openTestStore(t, t.TempDir(), 100_000, []string{"alice"})
	if err := store.Allocate("alice", 30_000); err != nil {
		t.Fatal(err)
	}
	var tableID string
	for id := range store.Snapshot().Tables {
		tableID = id
	}
	if err := store.Join(tableID, "alice"); err != nil {
		t.Fatal(err)
	}
	if err := store.RemoveMember("alice"); err == nil {
		t.Fatal("seated member was removed")
	}
	if err := store.Leave(tableID, "alice"); err != nil {
		t.Fatal(err)
	}
	if err := store.RemoveMember("alice"); err != nil {
		t.Fatalf("member should be removable after leaving the table: %v", err)
	}
}

func TestAccountsAndCredentialsAreStoredInSQLite(t *testing.T) {
	dir := t.TempDir()
	store := openTestStore(t, dir, 100_000, []string{"alice"})
	if err := store.SetPasscode("alice", "correct-horse"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "poker.db")); err != nil {
		t.Fatalf("sqlite database missing: %v", err)
	}
	var name, salt, hash string
	if err := store.db.QueryRow(`SELECT name, passcode_salt, passcode_hash FROM users WHERE id = 'alice'`).Scan(&name, &salt, &hash); err != nil {
		t.Fatal(err)
	}
	if name != "alice" || salt == "" || hash == "" {
		t.Fatalf("incomplete sqlite account: name=%q salt=%t hash=%t", name, salt != "", hash != "")
	}
	var stateJSON []byte
	if err := store.db.QueryRow(`SELECT state_json FROM app_state WHERE id = 1`).Scan(&stateJSON); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(stateJSON, []byte(`"credentials"`)) || bytes.Contains(stateJSON, []byte("correct-horse")) {
		t.Fatal("credential material leaked into generic state JSON")
	}
}

func TestLegacyJSONMigratesToSQLite(t *testing.T) {
	dir := t.TempDir()
	table, _ := game.NewTable("迁移测试桌", 100, 200)
	salt := []byte("0123456789abcdef")
	legacy := State{
		PoolTotal: 100_000, Reserve: 90_000,
		Members: map[string]*Member{"alice": {ID: "alice", Name: "Alice", Available: 10_000}},
		Tables:  map[string]*game.Table{table.ID: table},
		Credentials: map[string]Credential{"alice": {
			Salt: base64.RawURLEncoding.EncodeToString(salt),
			Hash: base64.RawURLEncoding.EncodeToString(derivePasscode("correct-horse", salt)),
		}},
	}
	content, _ := json.Marshal(legacy)
	if err := os.WriteFile(filepath.Join(dir, "state.json"), content, 0o600); err != nil {
		t.Fatal(err)
	}
	store := openTestStore(t, dir, 1, nil)
	if !store.Authenticate("alice", "correct-horse") || store.Snapshot().Members["alice"].Available != 10_000 {
		t.Fatal("legacy member, balance, or credential was not migrated")
	}
	if _, err := os.Stat(filepath.Join(dir, "poker.db")); err != nil {
		t.Fatalf("migration did not create sqlite database: %v", err)
	}
}

// A member who loses the last chip must lose the seat too, and the ledger must
// show the bust even though no value moves back into the wallet.
func TestBustedMemberIsRemovedWithoutRefund(t *testing.T) {
	store := openTestStore(t, t.TempDir(), 100_000, []string{"alice", "bob"})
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
	before := store.Snapshot()

	var busted, bustHand string
	for hand := 0; hand < 40 && busted == ""; hand++ {
		if err := store.Start(tableID); err != nil {
			t.Fatalf("hand %d start: %v", hand, err)
		}
		for step := 0; ; step++ {
			if step > 40 {
				t.Fatalf("hand %d never finished", hand)
			}
			table := store.Snapshot().Tables[tableID]
			if table.Stage == game.StageWaiting {
				break
			}
			if table.Turn < 0 || table.Seats[table.Turn] == nil {
				t.Fatalf("hand %d has no actor", hand)
			}
			if err := store.Act(tableID, table.Seats[table.Turn].UserID, "all-in", 0); err != nil {
				t.Fatalf("hand %d all-in: %v", hand, err)
			}
		}
		table := store.Snapshot().Tables[tableID]
		if table.LastResult != nil && len(table.LastResult.BustedIDs) > 0 {
			busted, bustHand = table.LastResult.BustedIDs[0], table.LastResult.HandID
		}
	}
	if busted == "" {
		t.Fatal("no member busted within 40 all-in hands")
	}

	after := store.Snapshot()
	for _, seat := range after.Tables[tableID].Seats {
		if seat != nil && seat.UserID == busted {
			t.Fatalf("%s still holds a seat after busting", busted)
		}
	}
	if after.Members[busted].Available != before.Members[busted].Available {
		t.Fatalf("bust refunded chips: before=%d after=%d",
			before.Members[busted].Available, after.Members[busted].Available)
	}
	recorded := false
	for _, entry := range after.Ledger {
		if entry.Kind == "table-bust" && entry.To == busted && entry.Reference == bustHand {
			recorded = true
		}
	}
	if !recorded {
		t.Fatalf("missing table-bust ledger entry for %s (hand %s)", busted, bustHand)
	}
	if after.Reserve != before.Reserve {
		t.Fatal("bust changed the reserve")
	}
}

// The room must deal the next hand by itself once the settlement window ends,
// otherwise one member who never closes the overlay stalls everybody.
func TestReadyCountdownStartsWithThreeReadyPlayers(t *testing.T) {
	users := []string{"alice", "bob", "carol", "dan"}
	store := openTestStore(t, t.TempDir(), 200_000, users)
	var tableID string
	for id := range store.Snapshot().Tables {
		tableID = id
	}
	for _, user := range users {
		if err := store.Allocate(user, 40_000); err != nil {
			t.Fatal(err)
		}
		if err := store.Join(tableID, user); err != nil {
			t.Fatal(err)
		}
	}
	other, err := store.CreateTable("Other", 500, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Join(other.ID, "alice"); err == nil {
		t.Fatal("joining a second table succeeded")
	}
	if member, _ := store.Member("alice"); member.Available != 0 {
		t.Fatalf("rejected join changed balance: %d", member.Available)
	}
	now := time.Now()
	if err := store.Prepare(other.ID, "alice", now); err == nil {
		t.Fatal("a non-seated player could ready")
	}
	for _, user := range users[:2] {
		if err := store.Prepare(tableID, user, now); err != nil {
			t.Fatal(err)
		}
	}
	if !store.Snapshot().Tables[tableID].ReadyDeadline.IsZero() {
		t.Fatal("only two players are ready")
	}
	if err := store.Prepare(tableID, "carol", now); err != nil {
		t.Fatal(err)
	}
	deadline := now.Add(game.ReadyWindow)
	if !store.Snapshot().Tables[tableID].ReadyDeadline.Equal(deadline) {
		t.Fatal("third ready player did not arm the deadline")
	}
	if err := store.Prepare(tableID, "alice", now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if started, err := store.AutoStartTables(deadline.Add(-time.Millisecond)); err != nil || len(started) != 0 {
		t.Fatalf("hand started early: %v, %v", started, err)
	}
	if started, err := store.AutoStartTables(deadline); err != nil || len(started) != 1 || started[0] != tableID {
		t.Fatalf("hand did not start at deadline: %v, %v", started, err)
	}
	table := store.Snapshot().Tables[tableID]
	if table.Stage != game.StagePreflop || len(table.Seats[3].Hole) != 2 {
		t.Fatal("unready player was not dealt in")
	}
}

// Upgrading an installation that still holds quota-redemption orders must not
// create or destroy chips: unfinished orders return to the wallet and already
// issued quota returns to the team reserve.
func TestLegacyRedemptionsAreFoldedBackOnUpgrade(t *testing.T) {
	dir := t.TempDir()
	store := openTestStore(t, dir, 100_000, []string{"alice"})
	if err := store.Allocate("alice", 30_000); err != nil {
		t.Fatal(err)
	}
	// Reproduce a database written while chips could still be redeemed: 10_000
	// chips sat in a pending order and 5_000 had already become quota.
	snapshot := store.Snapshot()
	snapshot.Members["alice"].Available = 15_000
	raw, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	var document map[string]any
	if err := json.Unmarshal(raw, &document); err != nil {
		t.Fatal(err)
	}
	document["issued"] = 5_000
	document["redemptions"] = map[string]any{
		"redeem_1": map[string]any{"user_id": "alice", "amount": 10_000, "status": "pending"},
		"redeem_2": map[string]any{"user_id": "alice", "amount": 5_000, "status": "issued"},
	}
	content, err := json.Marshal(document)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`UPDATE app_state SET state_json = ? WHERE id = 1`, content); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`UPDATE users SET available = 15000 WHERE id = 'alice'`); err != nil {
		t.Fatal(err)
	}
	_ = store.Close()

	reopened := openTestStore(t, dir, 999, nil)
	state := reopened.Snapshot()
	if state.Members["alice"].Available != 25_000 {
		t.Fatalf("pending redemption was not returned to the wallet: %d", state.Members["alice"].Available)
	}
	if state.Reserve != 75_000 {
		t.Fatalf("issued quota was not returned to the reserve: %d", state.Reserve)
	}
	if state.LegacyIssued != 0 || len(state.LegacyRedemptions) != 0 {
		t.Fatalf("legacy redemption data survived the upgrade: %#v", state.LegacyRedemptions)
	}
	if got := state.Reserve + state.Members["alice"].Available; got != state.PoolTotal {
		t.Fatalf("conservation broken by the upgrade: %d != %d", got, state.PoolTotal)
	}
}

// The room must fold for a member who walks away, or the whole table waits on
// a clock nobody can stop.
func TestAutoFoldExpiredFoldsTheIdlePlayer(t *testing.T) {
	store := openTestStore(t, t.TempDir(), 100_000, []string{"alice", "bob"})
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
	actor := table.Seats[table.Turn].UserID
	if folded, err := store.AutoFoldExpired(time.Now()); err != nil || len(folded) != 0 {
		t.Fatalf("folded before the clock ran out: %v %v", folded, err)
	}

	folded, err := store.AutoFoldExpired(time.Now().Add(game.TurnTimeout + time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if len(folded) != 1 || folded[0] != tableID {
		t.Fatalf("expired turn was not folded: %v", folded)
	}
	// Heads-up: the fold ends the hand and the pot goes to the other seat.
	after := store.Snapshot().Tables[tableID]
	if after.Stage != game.StageWaiting || after.LastResult == nil {
		t.Fatalf("hand did not settle: stage=%s", after.Stage)
	}
	var foldedSeat *game.Seat
	for _, seat := range after.Seats {
		if seat != nil && seat.UserID == actor {
			foldedSeat = seat
		}
	}
	if foldedSeat == nil || !foldedSeat.Folded {
		t.Fatalf("%s was not folded", actor)
	}
	recorded := false
	for _, entry := range store.Snapshot().Ledger {
		if entry.Kind == "timeout-fold" && entry.To == actor {
			recorded = true
		}
	}
	if !recorded {
		t.Fatalf("missing timeout-fold ledger entry for %s", actor)
	}
}

// Deleting a room must hand every seated stack back to its owner; chips may
// move, but they may never disappear.
func TestRemoveTableRefundsSeatedMembers(t *testing.T) {
	store := openTestStore(t, t.TempDir(), 100_000, []string{"alice", "bob"})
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
	before := store.Snapshot()

	if err := store.RemoveTable(tableID); err != nil {
		t.Fatal(err)
	}
	after := store.Snapshot()
	if _, ok := after.Tables[tableID]; ok {
		t.Fatal("table still exists after removal")
	}
	for _, name := range []string{"alice", "bob"} {
		if got := after.Members[name].Available; got != 40_000 {
			t.Fatalf("%s wallet after refund: %d, want 40000", name, got)
		}
	}
	if after.Reserve != before.Reserve {
		t.Fatalf("reserve moved: %d -> %d", before.Reserve, after.Reserve)
	}
	var cashOut, removed int
	for _, entry := range after.Ledger {
		switch entry.Kind {
		case "table-cash-out":
			if entry.From == tableID && entry.Amount == 40_000 {
				cashOut++
			}
		case "table-removed":
			removed++
		}
	}
	if cashOut != 2 || removed != 1 {
		t.Fatalf("ledger tail wrong: cash-out=%d removed=%d", cashOut, removed)
	}
}

// A room with a live pot cannot be deleted: the bets would have no owner.
func TestRemoveTableRefusesWhileAHandIsRunning(t *testing.T) {
	store := openTestStore(t, t.TempDir(), 100_000, []string{"alice", "bob"})
	_ = store.Allocate("alice", 40_000)
	_ = store.Allocate("bob", 40_000)
	var tableID string
	for id := range store.Snapshot().Tables {
		tableID = id
	}
	_ = store.Join(tableID, "alice")
	_ = store.Join(tableID, "bob")
	if err := store.Start(tableID); err != nil {
		t.Fatal(err)
	}
	if err := store.RemoveTable(tableID); err == nil {
		t.Fatal("removed a table in the middle of a hand")
	}
	if store.Snapshot().Tables[tableID] == nil {
		t.Fatal("table disappeared despite the refusal")
	}
}

// A new installation must be empty: no accounts nobody invited, no room nobody
// configured. Everything on screen has to come from registration or the admin
// console.
func TestFreshStoreHasNoSeededMembersOrTables(t *testing.T) {
	store, err := OpenStore(t.TempDir(), 100_000)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	state := store.Snapshot()
	if len(state.Members) != 0 {
		t.Fatalf("expected no members, got %d", len(state.Members))
	}
	if len(state.Tables) != 0 {
		t.Fatalf("expected no tables, got %d", len(state.Tables))
	}
	if state.Reserve != 100_000 || state.PoolTotal != 100_000 {
		t.Fatalf("pool should start untouched: %#v", state)
	}
}
