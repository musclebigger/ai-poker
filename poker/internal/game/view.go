package game

import "time"

type SeatView struct {
	UserID    string `json:"user_id"`
	Name      string `json:"name"`
	Position  int    `json:"position"`
	Stack     int64  `json:"stack"`
	Bet       int64  `json:"bet"`
	Hole      []Card `json:"hole,omitempty"`
	CardBacks int    `json:"card_backs,omitempty"`
	Folded    bool   `json:"folded"`
	AllIn     bool   `json:"all_in"`
	Ready     bool   `json:"ready"`
}

type TableView struct {
	ID            string      `json:"id"`
	Name          string      `json:"name"`
	SmallBlind    int64       `json:"small_blind"`
	BigBlind      int64       `json:"big_blind"`
	Seats         []*SeatView `json:"seats"`
	Dealer        int         `json:"dealer"`
	Turn          int         `json:"turn"`
	Stage         Stage       `json:"stage"`
	Board         []Card      `json:"board"`
	Pot           int64       `json:"pot"`
	CurrentBet    int64       `json:"current_bet"`
	MinimumRaise  int64       `json:"minimum_raise"`
	HandID        string      `json:"hand_id,omitempty"`
	LastResult    *HandResult `json:"last_result,omitempty"`
	ReadyDeadline *time.Time  `json:"ready_deadline,omitempty"`
	// TurnDeadline is when the player on turn is folded for not acting; the
	// client counts down to it so the seat never looks stuck.
	TurnDeadline time.Time `json:"turn_deadline,omitempty"`
	// TurnTimeout lets the client draw the countdown without hardcoding it.
	TurnTimeout int `json:"turn_timeout"`
	// Dismissed tells the caller whether they already closed the settlement
	// overlay for the last hand, so a reload does not replay it.
	Dismissed bool `json:"dismissed,omitempty"`
	// WinnerNames maps the winner IDs in LastResult to display names so the
	// settlement note stays readable after the players have left their seats.
	// It only covers players who took part in the finished hand, never the
	// team roster.
	WinnerNames map[string]string `json:"winner_names,omitempty"`
}

func (t *Table) ViewFor(userID string) TableView {
	view := TableView{
		ID: t.ID, Name: t.Name, SmallBlind: t.SmallBlind, BigBlind: t.BigBlind,
		Seats: make([]*SeatView, len(t.Seats)), Dealer: t.Dealer, Turn: t.Turn,
		Stage: t.Stage, Board: append([]Card(nil), t.Board...), Pot: t.Pot(),
		CurrentBet: t.CurrentBet, MinimumRaise: t.MinimumRaise, HandID: t.HandID,
		LastResult:   t.resultFor(userID),
		TurnDeadline: t.TurnDeadline, TurnTimeout: int(TurnTimeout / time.Second),
		Dismissed: t.Dismissals[userID],
	}
	if !t.ReadyDeadline.IsZero() {
		deadline := t.ReadyDeadline
		view.ReadyDeadline = &deadline
	}
	for i, seat := range t.Seats {
		if seat == nil {
			continue
		}
		sv := &SeatView{UserID: seat.UserID, Name: seat.Name, Position: seat.Position, Stack: seat.Stack, Bet: seat.Bet, Folded: seat.Folded, AllIn: seat.AllIn, Ready: seat.Ready}
		if seat.UserID == userID {
			sv.Hole = append([]Card(nil), seat.Hole...)
		} else if len(seat.Hole) > 0 {
			sv.CardBacks = len(seat.Hole)
		}
		view.Seats[i] = sv
	}
	return view
}

// resultFor hides every winning hand the caller is not entitled to see: the
// winner sees their own cards while deciding, and once a winner decides to
// show, everybody sees that hand.
func (t *Table) resultFor(userID string) *HandResult {
	if t.LastResult == nil {
		return nil
	}
	copied := *t.LastResult
	if len(t.LastResult.Reveals) == 0 {
		return &copied
	}
	copied.Reveals = make([]Reveal, 0, len(t.LastResult.Reveals))
	for _, reveal := range t.LastResult.Reveals {
		// The owner sees the hand only while deciding; a mucked hand disappears
		// for everybody, and a shown hand becomes public.
		visible := reveal.Decision == RevealShow ||
			(reveal.Decision == RevealPending && reveal.UserID == userID)
		if !visible {
			copied.Reveals = append(copied.Reveals, Reveal{UserID: reveal.UserID, Name: reveal.Name, Decision: reveal.Decision})
			continue
		}
		shown := reveal
		shown.Hole = append([]Card(nil), reveal.Hole...)
		copied.Reveals = append(copied.Reveals, shown)
	}
	return &copied
}
