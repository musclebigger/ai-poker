package app

import "testing"

func TestStorePersistsAndConservesPool(t *testing.T) {
	dir := t.TempDir()
	store, err := OpenStore(dir, 100_000, []string{"alice", "bob"})
	if err != nil {
		t.Fatal(err)
	}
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
	if err := store.Join(tableID, "alice", 0, 20_000); err != nil {
		t.Fatal(err)
	}
	if err := store.Join(tableID, "bob", 3, 20_000); err != nil {
		t.Fatal(err)
	}

	reloaded, err := OpenStore(dir, 999, nil)
	if err != nil {
		t.Fatal(err)
	}
	got := reloaded.Snapshot()
	if got.PoolTotal != 100_000 || got.Members["alice"].Available != 20_000 {
		t.Fatalf("wrong persisted state: %#v", got)
	}
}

func TestRedemptionMovesValueToIssued(t *testing.T) {
	store, err := OpenStore(t.TempDir(), 100_000, []string{"alice"})
	if err != nil {
		t.Fatal(err)
	}
	_ = store.Allocate("alice", 30_000)
	_ = store.BindOneAPI("alice", 42)
	order, err := store.BeginRedemption("alice", 10_000)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.CompleteRedemption(order.ID, "simulated", "test"); err != nil {
		t.Fatal(err)
	}
	state := store.Snapshot()
	if state.Issued != 10_000 || state.Members["alice"].Available != 20_000 {
		t.Fatalf("wrong redemption balances: %#v", state)
	}
}

func TestRejectedRedemptionRefunds(t *testing.T) {
	store, _ := OpenStore(t.TempDir(), 100_000, []string{"alice"})
	_ = store.Allocate("alice", 30_000)
	_ = store.BindOneAPI("alice", 42)
	order, _ := store.BeginRedemption("alice", 10_000)
	if err := store.CompleteRedemption(order.ID, "rejected", "no"); err != nil {
		t.Fatal(err)
	}
	if got := store.Snapshot().Members["alice"].Available; got != 30_000 {
		t.Fatalf("expected refund, got %d", got)
	}
}

func TestPasscodeAuthentication(t *testing.T) {
	store, _ := OpenStore(t.TempDir(), 100_000, []string{"alice"})
	if err := store.SetPasscode("alice", "correct-horse"); err != nil {
		t.Fatal(err)
	}
	if !store.Authenticate("alice", "correct-horse") {
		t.Fatal("valid passcode was rejected")
	}
	if store.Authenticate("alice", "wrong-passcode") {
		t.Fatal("invalid passcode was accepted")
	}
	reloaded, err := OpenStore(store.path[:len(store.path)-len("state.json")], 100_000, nil)
	if err != nil || !reloaded.Authenticate("alice", "correct-horse") {
		t.Fatal("persisted credential could not authenticate")
	}
}

func TestAdminCanAddMemberAndTable(t *testing.T) {
	store, _ := OpenStore(t.TempDir(), 100_000, []string{"alice"})
	member, err := store.AddMember("Eve")
	if err != nil || member.ID != "eve" {
		t.Fatalf("add member: member=%#v err=%v", member, err)
	}
	if _, err := store.AddMember("Eve"); err == nil {
		t.Fatal("duplicate member should fail")
	}
	table, err := store.CreateTable("午间桌", 100, 200)
	if err != nil || table.BigBlind != 200 {
		t.Fatalf("create table: table=%#v err=%v", table, err)
	}
}
