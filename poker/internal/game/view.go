package game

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
}

type TableView struct {
	ID           string      `json:"id"`
	Name         string      `json:"name"`
	SmallBlind   int64       `json:"small_blind"`
	BigBlind     int64       `json:"big_blind"`
	Seats        []*SeatView `json:"seats"`
	Dealer       int         `json:"dealer"`
	Turn         int         `json:"turn"`
	Stage        Stage       `json:"stage"`
	Board        []Card      `json:"board"`
	Pot          int64       `json:"pot"`
	CurrentBet   int64       `json:"current_bet"`
	MinimumRaise int64       `json:"minimum_raise"`
	HandID       string      `json:"hand_id,omitempty"`
	LastResult   *HandResult `json:"last_result,omitempty"`
}

func (t *Table) ViewFor(userID string) TableView {
	view := TableView{
		ID: t.ID, Name: t.Name, SmallBlind: t.SmallBlind, BigBlind: t.BigBlind,
		Seats: make([]*SeatView, len(t.Seats)), Dealer: t.Dealer, Turn: t.Turn,
		Stage: t.Stage, Board: append([]Card(nil), t.Board...), Pot: t.Pot(),
		CurrentBet: t.CurrentBet, MinimumRaise: t.MinimumRaise, HandID: t.HandID,
		LastResult: t.LastResult,
	}
	showdown := t.Stage == StageWaiting && t.LastResult != nil && t.LastResult.Summary == "摊牌结算完成"
	for i, seat := range t.Seats {
		if seat == nil {
			continue
		}
		sv := &SeatView{UserID: seat.UserID, Name: seat.Name, Position: seat.Position, Stack: seat.Stack, Bet: seat.Bet, Folded: seat.Folded, AllIn: seat.AllIn}
		if seat.UserID == userID || showdown {
			sv.Hole = append([]Card(nil), seat.Hole...)
		} else if len(seat.Hole) > 0 {
			sv.CardBacks = len(seat.Hole)
		}
		view.Seats[i] = sv
	}
	return view
}
