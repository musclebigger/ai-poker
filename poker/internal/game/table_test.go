package game

import "testing"

func TestFoldAwardsPotAndConservesStacks(t *testing.T) {
	table, _ := NewTable("test", 50, 100)
	_ = table.Join("a", "Alice", 0, 20_000)
	_ = table.Join("b", "Bob", 3, 20_000)
	if err := table.Start(); err != nil {
		t.Fatal(err)
	}
	actor := table.Seats[table.Turn].UserID
	if err := table.Act(actor, "fold", 0); err != nil {
		t.Fatal(err)
	}
	if table.Stage != StageWaiting || table.LastResult == nil {
		t.Fatal("hand should finish after a fold heads-up")
	}
	var total int64
	for _, seat := range table.Seats {
		if seat != nil {
			total += seat.Stack
		}
	}
	if total != 40_000 {
		t.Fatalf("stack conservation failed: %d", total)
	}
}

func TestCheckCallRunsToShowdown(t *testing.T) {
	table, _ := NewTable("test", 50, 100)
	_ = table.Join("a", "Alice", 0, 20_000)
	_ = table.Join("b", "Bob", 3, 20_000)
	if err := table.Start(); err != nil {
		t.Fatal(err)
	}
	for steps := 0; table.Stage != StageWaiting && steps < 30; steps++ {
		seat := table.Seats[table.Turn]
		action := "check"
		if table.CurrentBet-seat.Bet > 0 {
			action = "call"
		}
		if err := table.Act(seat.UserID, action, 0); err != nil {
			t.Fatalf("step %d (%s): %v", steps, action, err)
		}
	}
	if table.Stage != StageWaiting || len(table.Board) != 5 || table.LastResult == nil {
		t.Fatalf("showdown did not finish: stage=%s board=%d", table.Stage, len(table.Board))
	}
}

func TestSidePotSettlement(t *testing.T) {
	table, _ := NewTable("test", 50, 100)
	table.Stage = StageRiver
	table.HandID = "hand_test"
	table.Board = []Card{{2, Clubs}, {3, Diamonds}, {7, Hearts}, {8, Spades}, {11, Clubs}}
	table.Seats[0] = &Seat{UserID: "a", Name: "A", TotalBet: 100, AllIn: true, Hole: []Card{{14, Spades}, {14, Hearts}}}
	table.Seats[1] = &Seat{UserID: "b", Name: "B", TotalBet: 200, AllIn: true, Hole: []Card{{13, Spades}, {13, Hearts}}}
	table.Seats[2] = &Seat{UserID: "c", Name: "C", TotalBet: 200, AllIn: true, Hole: []Card{{12, Spades}, {12, Hearts}}}
	table.showdown()
	if table.Seats[0].Stack != 300 || table.Seats[1].Stack != 200 || table.Seats[2].Stack != 0 {
		t.Fatalf("wrong side pots: A=%d B=%d C=%d", table.Seats[0].Stack, table.Seats[1].Stack, table.Seats[2].Stack)
	}
	if len(table.LastResult.Pots) != 2 {
		t.Fatalf("expected main and side pot, got %d", len(table.LastResult.Pots))
	}
}

func TestViewHidesOtherHoleCards(t *testing.T) {
	table, _ := NewTable("test", 50, 100)
	_ = table.Join("a", "Alice", 0, 20_000)
	_ = table.Join("b", "Bob", 3, 20_000)
	_ = table.Start()
	view := table.ViewFor("a")
	if len(view.Seats[0].Hole) != 2 || len(view.Seats[3].Hole) != 0 || view.Seats[3].CardBacks != 2 {
		t.Fatalf("hole card privacy failed: %#v %#v", view.Seats[0], view.Seats[3])
	}
}
