package game

import (
	"testing"
	"time"
)

func TestFoldAwardsPotAndConservesStacks(t *testing.T) {
	table, _ := NewTable("test", 50, 100)
	_, _ = table.Join("a", "Alice", 20_000)
	_, _ = table.Join("b", "Bob", 20_000)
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
	_, _ = table.Join("a", "Alice", 20_000)
	_, _ = table.Join("b", "Bob", 20_000)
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
	if table.Stage != StageWaiting || table.LastResult == nil {
		t.Fatalf("showdown did not settle: stage=%s", table.Stage)
	}
	// A settled table holds no visible cards: the board is cleared and the
	// winning hand only survives inside the settlement overlay.
	if len(table.Board) != 0 {
		t.Fatalf("settled table still shows a board: %d cards", len(table.Board))
	}
	for _, seat := range table.Seats {
		if seat != nil && len(seat.Hole) != 0 {
			t.Fatalf("seat %s kept hole cards after settlement", seat.UserID)
		}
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
	if table.Seats[0].Stack != 300 || table.Seats[1].Stack != 200 {
		t.Fatalf("wrong side pots: A=%d B=%d", table.Seats[0].Stack, table.Seats[1].Stack)
	}
	if len(table.LastResult.Pots) != 2 {
		t.Fatalf("expected main and side pot, got %d", len(table.LastResult.Pots))
	}
}

// A player with no chips left used to keep the seat, so the room showed a seat
// that could never post a blind again. Settlement must release it instead.
func TestBustedSeatIsReleasedAtSettlement(t *testing.T) {
	table, _ := NewTable("test", 50, 100)
	table.Stage = StageRiver
	table.HandID = "hand_test"
	table.Dealer = 2
	table.Board = []Card{{2, Clubs}, {3, Diamonds}, {7, Hearts}, {8, Spades}, {11, Clubs}}
	table.Seats[0] = &Seat{UserID: "a", Name: "A", TotalBet: 100, AllIn: true, Hole: []Card{{14, Spades}, {14, Hearts}}}
	table.Seats[1] = &Seat{UserID: "b", Name: "B", TotalBet: 200, AllIn: true, Hole: []Card{{13, Spades}, {13, Hearts}}}
	table.Seats[2] = &Seat{UserID: "c", Name: "C", TotalBet: 200, AllIn: true, Hole: []Card{{12, Spades}, {12, Hearts}}}

	table.showdown()

	if table.Seats[2] != nil {
		t.Fatal("busted player still holds a seat")
	}
	if len(table.LastResult.BustedIDs) != 1 || table.LastResult.BustedIDs[0] != "c" {
		t.Fatalf("busted players not reported: %v", table.LastResult.BustedIDs)
	}
	for _, seat := range table.Seats {
		if seat != nil && seat.Stack <= 0 {
			t.Fatalf("seat %s kept a zero stack", seat.UserID)
		}
	}
	if table.Dealer != 1 {
		t.Fatalf("dealer button should move off the released seat, got %d", table.Dealer)
	}
	if _, err := table.Join("c", "C", 20_000); err != nil {
		t.Fatalf("released seat should accept a new buy-in: %v", err)
	}
}

// Every settled hand must leave only seats that can post a blind, no matter
// which side wins the all-in.
func TestAllInHandsNeverLeaveZeroStackSeats(t *testing.T) {
	table, _ := NewTable("test", 50, 100)
	_, _ = table.Join("a", "Alice", 20_000)
	_, _ = table.Join("b", "Bob", 20_000)
	for hand := 0; hand < 20; hand++ {
		if table.playableCount() < 2 {
			return
		}
		if err := table.Start(); err != nil {
			t.Fatalf("hand %d start: %v", hand, err)
		}
		for steps := 0; table.Stage != StageWaiting; steps++ {
			if steps > 40 {
				t.Fatalf("hand %d did not finish", hand)
			}
			seat := table.Seats[table.Turn]
			if err := table.Act(seat.UserID, "all-in", 0); err != nil {
				t.Fatalf("hand %d all-in: %v", hand, err)
			}
		}
		for position, seat := range table.Seats {
			if seat != nil && seat.Stack <= 0 {
				t.Fatalf("hand %d left a zero stack on seat %d", hand, position)
			}
		}
	}
}

func TestViewHidesOtherHoleCards(t *testing.T) {
	table, _ := NewTable("test", 50, 100)
	if position, err := table.Join("a", "Alice", 20_000); err != nil || position != 0 {
		t.Fatalf("auto seat assignment failed: position=%d err=%v", position, err)
	}
	if position, err := table.Join("b", "Bob", 20_000); err != nil || position != 1 {
		t.Fatalf("second seat should be the next free one: position=%d err=%v", position, err)
	}
	_ = table.Start()
	view := table.ViewFor("a")
	if len(view.Seats[0].Hole) != 2 || len(view.Seats[1].Hole) != 0 || view.Seats[1].CardBacks != 2 {
		t.Fatalf("hole card privacy failed: %#v %#v", view.Seats[0], view.Seats[1])
	}
}

// settledAcesTable returns a table where "a" won with a pair of aces and "b"
// lost, with both players still holding chips so neither seat is released.
func settledAcesTable(t *testing.T) *Table {
	t.Helper()
	table, _ := NewTable("test", 50, 100)
	table.Stage = StageRiver
	table.HandID = "hand_reveal"
	table.Board = []Card{{2, Clubs}, {3, Diamonds}, {7, Hearts}, {8, Spades}, {11, Clubs}}
	table.Seats[0] = &Seat{UserID: "a", Name: "A", Stack: 1_000, TotalBet: 100, Hole: []Card{{14, Spades}, {14, Hearts}}}
	table.Seats[1] = &Seat{UserID: "b", Name: "B", Stack: 1_000, TotalBet: 100, Hole: []Card{{13, Spades}, {13, Hearts}}}
	table.showdown()
	return table
}

func TestWinningHandStaysHiddenUntilTheWinnerShowsIt(t *testing.T) {
	table := settledAcesTable(t)
	if len(table.LastResult.Reveals) != 1 || table.LastResult.Reveals[0].UserID != "a" {
		t.Fatalf("winner not recorded: %+v", table.LastResult.Reveals)
	}
	if hole := table.ViewFor("a").LastResult.Reveals[0].Hole; len(hole) != 2 {
		t.Fatalf("winner cannot see their own hand: %v", hole)
	}
	if hole := table.ViewFor("b").LastResult.Reveals[0].Hole; len(hole) != 0 {
		t.Fatalf("loser saw the winning hand before a decision: %v", hole)
	}
	if err := table.Reveal("b", true); err == nil {
		t.Fatal("a non-winner was allowed to reveal the hand")
	}
	if err := table.Reveal("a", true); err != nil {
		t.Fatal(err)
	}
	if hole := table.ViewFor("b").LastResult.Reveals[0].Hole; len(hole) != 2 {
		t.Fatalf("shown hand is not visible to the table: %v", hole)
	}
	if err := table.Reveal("a", false); err == nil {
		t.Fatal("the same hand accepted a second decision")
	}
}

func TestMuckedWinningHandStaysPrivate(t *testing.T) {
	table := settledAcesTable(t)
	if err := table.Reveal("a", false); err != nil {
		t.Fatal(err)
	}
	for _, viewer := range []string{"a", "b"} {
		reveal := table.ViewFor(viewer).LastResult.Reveals[0]
		if len(reveal.Hole) != 0 {
			t.Fatalf("%s saw a mucked hand: %v", viewer, reveal.Hole)
		}
		if reveal.Decision != RevealMuck {
			t.Fatalf("decision not published: %q", reveal.Decision)
		}
	}
}

func TestClosingSettlementDoesNotReadyPlayers(t *testing.T) {
	table := settledAcesTable(t)
	now := table.LastResult.At
	for _, member := range []string{"a", "b"} {
		if err := table.Dismiss(member); err != nil {
			t.Fatal(err)
		}
	}
	if table.ReadyToStart(now.Add(ReadyWindow)) {
		t.Fatal("closing the settlement bypassed readiness")
	}
	for _, member := range []string{"a", "b"} {
		if err := table.Prepare(member, now); err != nil {
			t.Fatal(err)
		}
	}
	if !table.ReadyToStart(now) {
		t.Fatal("everyone is ready but the hand cannot start")
	}
	if err := table.Start(); err != nil {
		t.Fatal(err)
	}
	if table.LastResult != nil || !table.ReadyDeadline.IsZero() || table.readyCount() != 0 {
		t.Fatal("starting a hand left readiness or settlement state behind")
	}
}

// A player who never acts must lose the hand instead of freezing the table.
func TestTurnClockFoldsTheSeatThatRanOutOfTime(t *testing.T) {
	table, _ := NewTable("test", 50, 100)
	_, _ = table.Join("a", "Alice", 20_000)
	_, _ = table.Join("b", "Bob", 20_000)
	if err := table.Start(); err != nil {
		t.Fatal(err)
	}
	actor := table.Seats[table.Turn].UserID
	if left := time.Until(table.TurnDeadline); left <= 0 || left > TurnTimeout {
		t.Fatalf("turn clock not armed: %s", left)
	}
	if left := time.Until(table.ViewFor("a").TurnDeadline); left <= 0 {
		t.Fatalf("view does not expose the turn clock: %s", left)
	}
	if _, folded := table.FoldExpired(time.Now()); folded {
		t.Fatal("folded the hand before the clock ran out")
	}
	late := time.Now().Add(TurnTimeout + time.Second)
	if userID, ok := table.ExpiredTurn(late); !ok || userID != actor {
		t.Fatalf("clock did not expire for %s: %q %v", actor, userID, ok)
	}
	foldedID, ok := table.FoldExpired(late)
	if !ok || foldedID != actor {
		t.Fatalf("expired seat was not folded: %q %v", foldedID, ok)
	}
	// Heads-up: that single fold ends the hand, and no clock may survive it.
	if table.Stage != StageWaiting || !table.TurnDeadline.IsZero() {
		t.Fatalf("stale clock after settlement: stage=%s deadline=%s", table.Stage, table.TurnDeadline)
	}
}

// Every action must hand a full clock to the next player; inheriting a nearly
// expired one would fold somebody who has only just been put on turn.
func TestTurnClockRestartsForEachActor(t *testing.T) {
	table, _ := NewTable("test", 50, 100)
	for _, id := range []string{"a", "b", "c"} {
		if _, err := table.Join(id, id, 20_000); err != nil {
			t.Fatal(err)
		}
	}
	if err := table.Start(); err != nil {
		t.Fatal(err)
	}
	for step := 0; step < 3; step++ {
		seat := table.Seats[table.Turn]
		action := "call"
		if table.CurrentBet == seat.Bet {
			action = "check"
		}
		table.TurnDeadline = time.Now().Add(-time.Second) // pretend the clock just ran out
		if err := table.Act(seat.UserID, action, 0); err != nil {
			t.Fatalf("step %d: %v", step, err)
		}
		if table.Stage == StageWaiting {
			break
		}
		if left := time.Until(table.TurnDeadline); left < TurnTimeout-time.Second || left > TurnTimeout {
			t.Fatalf("step %d: next actor got %s on the clock", step, left)
		}
	}
}


// A shove must stop at the deepest stack that can still call it: chips above
// that point would only be handed back at settlement.
func TestAllInIsCappedAtWhatTheOpponentCanCall(t *testing.T) {
	table, _ := NewTable("test", 50, 100)
	_, _ = table.Join("a", "Alice", 20_000)
	_, _ = table.Join("b", "Bob", 400)
	if err := table.Start(); err != nil {
		t.Fatal(err)
	}
	if err := table.Act("a", "all-in", 0); err != nil {
		t.Fatal(err)
	}
	seat := table.seatOf("a")
	// Bob brought 400 and can reach nothing beyond it, so the shove stops there.
	if seat.Bet != 400 || seat.Stack != 19_600 {
		t.Fatalf("shove not capped: bet=%d stack=%d", seat.Bet, seat.Stack)
	}
	if seat.AllIn {
		t.Fatal("a capped shove must not mark the seat all-in")
	}
	if err := table.Act("b", "call", 0); err != nil {
		t.Fatal(err)
	}
	// Bob is all-in, so Alice just checks down the remaining streets.
	for steps := 0; table.Stage != StageWaiting && steps < 20; steps++ {
		actor := table.Seats[table.Turn]
		if actor == nil {
			break
		}
		if err := table.Act(actor.UserID, "check", 0); err != nil {
			t.Fatalf("check on a dry board: %v", err)
		}
	}
	if table.Stage != StageWaiting || table.LastResult == nil {
		t.Fatal("hand should settle once the short stack calls")
	}
	for _, pot := range table.LastResult.Pots {
		if pot.Uncalled {
			t.Fatalf("capped shove still produced an uncalled slice: %+v", pot)
		}
	}
	var total int64
	for _, held := range table.Seats {
		if held != nil {
			total += held.Stack
		}
	}
	if total != 20_400 {
		t.Fatalf("stack conservation failed: %d", total)
	}
}

// With one opponent all-in there is nobody left to match a raise, so the table
// refuses it instead of accepting chips that would come back.
func TestRaiseIsRefusedOnceTheOpponentIsAllIn(t *testing.T) {
	table, _ := NewTable("test", 50, 100)
	_, _ = table.Join("a", "Alice", 20_000)
	_, _ = table.Join("b", "Bob", 500)
	if err := table.Start(); err != nil {
		t.Fatal(err)
	}
	if err := table.Act("a", "call", 0); err != nil {
		t.Fatal(err)
	}
	if err := table.Act("b", "all-in", 0); err != nil {
		t.Fatal(err)
	}
	if err := table.Act("a", "raise", 5_000); err == nil {
		t.Fatal("raise should be refused when the only opponent is all-in")
	}
	if table.CurrentBet != 500 {
		t.Fatalf("a refused raise must not move the bet, got %d", table.CurrentBet)
	}
	if err := table.Act("a", "call", 0); err != nil {
		t.Fatalf("calling the shove should still work: %v", err)
	}
}

// A betting level only one player reached is a refund, not a pot: it goes back
// to its owner and never asks them to show a hand.
func TestUncalledBetIsReturnedInsteadOfWon(t *testing.T) {
	table, _ := NewTable("test", 50, 100)
	table.Stage = StageRiver
	table.HandID = "hand_test"
	table.Board = []Card{{2, Clubs}, {3, Diamonds}, {7, Hearts}, {8, Spades}, {11, Clubs}}
	table.Seats[0] = &Seat{UserID: "a", Name: "A", TotalBet: 600, AllIn: true, Hole: []Card{{9, Spades}, {4, Hearts}}}
	table.Seats[1] = &Seat{UserID: "b", Name: "B", TotalBet: 400, AllIn: true, Hole: []Card{{14, Diamonds}, {14, Clubs}}}

	table.showdown()

	if got := table.seatOf("b").Stack; got != 800 {
		t.Fatalf("main pot should go to the best hand, got %d", got)
	}
	if got := table.seatOf("a").Stack; got != 200 {
		t.Fatalf("uncalled 200 should return to A, got %d", got)
	}
	result := table.LastResult
	if len(result.Pots) != 2 || !result.Pots[1].Uncalled || result.Pots[1].Amount != 200 {
		t.Fatalf("uncalled slice not reported: %+v", result.Pots)
	}
	if len(result.Reveals) != 1 || result.Reveals[0].UserID != "b" {
		t.Fatalf("a refund must not ask for a reveal: %+v", result.Reveals)
	}
}

// Three-handed, the ceiling follows the deepest live opponent rather than the
// all-in amount, so a big stack may still raise over a short shove.
func TestBetCeilingFollowsTheDeepestLiveOpponent(t *testing.T) {
	table, _ := NewTable("test", 50, 100)
	table.Seats[0] = &Seat{UserID: "a", Bet: 500, Stack: 19_500}
	table.Seats[1] = &Seat{UserID: "b", Bet: 500, Stack: 0, AllIn: true}
	table.Seats[2] = &Seat{UserID: "c", Bet: 0, Stack: 8_000}

	if got := table.betCeiling(table.Seats[0]); got != 8_000 {
		t.Fatalf("ceiling should follow the live 8000 stack, got %d", got)
	}
	table.Seats[2].Folded = true
	if got := table.betCeiling(table.Seats[0]); got != 500 {
		t.Fatalf("ceiling should drop to the lone all-in, got %d", got)
	}
}
