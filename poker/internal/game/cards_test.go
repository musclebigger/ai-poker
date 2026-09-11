package game

import "testing"

func TestEvaluateRanking(t *testing.T) {
	royal := []Card{{14, Spades}, {13, Spades}, {12, Spades}, {11, Spades}, {10, Spades}, {2, Clubs}, {3, Hearts}}
	quads := []Card{{9, Spades}, {9, Hearts}, {9, Diamonds}, {9, Clubs}, {14, Spades}, {2, Clubs}, {3, Hearts}}
	if got := Evaluate(royal); got.Category != 8 || got.Ranks[0] != 14 {
		t.Fatalf("royal flush evaluated as %#v", got)
	}
	if Evaluate(royal).Score() <= Evaluate(quads).Score() {
		t.Fatal("straight flush must beat four of a kind")
	}
}

func TestEvaluateWheelStraight(t *testing.T) {
	wheel := []Card{{14, Spades}, {2, Hearts}, {3, Diamonds}, {4, Clubs}, {5, Spades}}
	got := Evaluate(wheel)
	if got.Category != 4 || got.Ranks[0] != 5 {
		t.Fatalf("wheel evaluated as %#v", got)
	}
}

func TestPairKickersBreakTie(t *testing.T) {
	a := []Card{{14, Spades}, {14, Hearts}, {13, Diamonds}, {11, Clubs}, {9, Spades}}
	b := []Card{{14, Diamonds}, {14, Clubs}, {12, Diamonds}, {11, Hearts}, {9, Clubs}}
	if Evaluate(a).Score() <= Evaluate(b).Score() {
		t.Fatal("king kicker should win")
	}
}
