package game

import (
	"errors"
	"fmt"
	"sort"
	"time"
)

type Stage string

const (
	StageWaiting Stage = "waiting"
	StagePreflop Stage = "preflop"
	StageFlop    Stage = "flop"
	StageTurn    Stage = "turn"
	StageRiver   Stage = "river"
)

type Seat struct {
	UserID   string `json:"user_id"`
	Name     string `json:"name"`
	Position int    `json:"position"`
	Stack    int64  `json:"stack"`
	Bet      int64  `json:"bet"`
	TotalBet int64  `json:"total_bet"`
	Hole     []Card `json:"hole,omitempty"`
	Folded   bool   `json:"folded"`
	AllIn    bool   `json:"all_in"`
	Acted    bool   `json:"-"`
}

type PotResult struct {
	Amount    int64    `json:"amount"`
	WinnerIDs []string `json:"winner_ids"`
	HandName  string   `json:"hand_name"`
}

type HandResult struct {
	HandID  string      `json:"hand_id"`
	Pots    []PotResult `json:"pots"`
	Summary string      `json:"summary"`
	At      time.Time   `json:"at"`
}

type Table struct {
	ID           string      `json:"id"`
	Name         string      `json:"name"`
	SmallBlind   int64       `json:"small_blind"`
	BigBlind     int64       `json:"big_blind"`
	Seats        []*Seat     `json:"seats"`
	Dealer       int         `json:"dealer"`
	Turn         int         `json:"turn"`
	Stage        Stage       `json:"stage"`
	Board        []Card      `json:"board"`
	CurrentBet   int64       `json:"current_bet"`
	MinimumRaise int64       `json:"minimum_raise"`
	HandID       string      `json:"hand_id,omitempty"`
	LastResult   *HandResult `json:"last_result,omitempty"`
	Deck         []Card      `json:"deck,omitempty"`
	NextCard     int         `json:"next_card,omitempty"`
}

func NewTable(name string, smallBlind, bigBlind int64) (*Table, error) {
	if name == "" || smallBlind <= 0 || bigBlind < smallBlind*2 {
		return nil, errors.New("invalid table name or blinds")
	}
	return &Table{
		ID: randomID("table"), Name: name, SmallBlind: smallBlind, BigBlind: bigBlind,
		Seats: make([]*Seat, 6), Dealer: -1, Turn: -1, Stage: StageWaiting,
	}, nil
}

func (t *Table) Pot() int64 {
	var total int64
	for _, seat := range t.Seats {
		if seat != nil {
			total += seat.TotalBet
		}
	}
	return total
}

func (t *Table) Join(userID, name string, position int, buyIn int64) error {
	if t.Stage != StageWaiting {
		return errors.New("只能在两手牌之间入座")
	}
	if position < 0 || position >= len(t.Seats) || t.Seats[position] != nil {
		return errors.New("座位不可用")
	}
	if buyIn < t.BigBlind*20 {
		return fmt.Errorf("买入至少需要 %d", t.BigBlind*20)
	}
	for _, seat := range t.Seats {
		if seat != nil && seat.UserID == userID {
			return errors.New("用户已经在本桌")
		}
	}
	t.Seats[position] = &Seat{UserID: userID, Name: name, Position: position, Stack: buyIn}
	return nil
}

func (t *Table) Leave(userID string) (int64, error) {
	if t.Stage != StageWaiting {
		return 0, errors.New("一手牌进行中，暂时不能离桌")
	}
	for i, seat := range t.Seats {
		if seat != nil && seat.UserID == userID {
			stack := seat.Stack
			t.Seats[i] = nil
			return stack, nil
		}
	}
	return 0, errors.New("用户不在本桌")
}

func (t *Table) Start() error {
	if t.Stage != StageWaiting {
		return errors.New("牌局已经开始")
	}
	if t.playableCount() < 2 {
		return errors.New("至少需要两名有余额的玩家")
	}
	t.Deck = NewDeck()
	if err := Shuffle(t.Deck); err != nil {
		return err
	}
	t.NextCard = 0
	t.Board = nil
	t.HandID = randomID("hand")
	t.LastResult = nil
	t.Stage = StagePreflop
	t.Dealer = t.nextPlayable(t.Dealer)
	for _, seat := range t.Seats {
		if seat == nil {
			continue
		}
		seat.Bet, seat.TotalBet = 0, 0
		seat.Hole = nil
		seat.Folded = seat.Stack <= 0
		seat.AllIn = false
		seat.Acted = false
	}
	for round := 0; round < 2; round++ {
		for pos := t.nextPlayable(t.Dealer); pos != t.Dealer; pos = t.nextPlayable(pos) {
			t.Seats[pos].Hole = append(t.Seats[pos].Hole, t.draw())
		}
		t.Seats[t.Dealer].Hole = append(t.Seats[t.Dealer].Hole, t.draw())
	}

	sb := t.nextPlayable(t.Dealer)
	bb := t.nextPlayable(sb)
	if t.playableCount() == 2 {
		sb = t.Dealer
		bb = t.nextPlayable(t.Dealer)
	}
	t.postBlind(sb, t.SmallBlind)
	t.postBlind(bb, t.BigBlind)
	t.CurrentBet = max(t.Seats[sb].Bet, t.Seats[bb].Bet)
	t.MinimumRaise = t.BigBlind
	t.Turn = t.nextActor(bb)
	if t.Turn == -1 {
		t.advanceUntilActionOrFinish()
	}
	return nil
}

func (t *Table) Act(userID, action string, amount int64) error {
	if t.Stage == StageWaiting || t.Turn < 0 || t.Seats[t.Turn] == nil {
		return errors.New("当前没有可操作的牌局")
	}
	seat := t.Seats[t.Turn]
	if seat.UserID != userID {
		return errors.New("还没有轮到你")
	}
	toCall := t.CurrentBet - seat.Bet
	switch action {
	case "fold":
		seat.Folded, seat.Acted = true, true
	case "check":
		if toCall != 0 {
			return errors.New("当前不能过牌")
		}
		seat.Acted = true
	case "call":
		if toCall <= 0 {
			return errors.New("当前无需跟注")
		}
		t.commit(seat, min(toCall, seat.Stack))
		seat.Acted = true
	case "bet", "raise":
		if amount <= t.CurrentBet || amount <= seat.Bet {
			return errors.New("加注目标必须高于当前下注")
		}
		add := amount - seat.Bet
		if add > seat.Stack {
			return errors.New("余额不足")
		}
		raiseBy := amount - t.CurrentBet
		if raiseBy < t.MinimumRaise && add != seat.Stack {
			return fmt.Errorf("最小加注到 %d", t.CurrentBet+t.MinimumRaise)
		}
		if raiseBy >= t.MinimumRaise {
			t.MinimumRaise = raiseBy
		}
		t.commit(seat, add)
		t.CurrentBet = amount
		for _, other := range t.Seats {
			if other != nil && other != seat && !other.Folded && !other.AllIn {
				other.Acted = false
			}
		}
		seat.Acted = true
	case "all-in":
		if seat.Stack == 0 {
			return errors.New("已经全下")
		}
		newBet := seat.Bet + seat.Stack
		raiseBy := newBet - t.CurrentBet
		t.commit(seat, seat.Stack)
		if newBet > t.CurrentBet {
			if raiseBy >= t.MinimumRaise {
				t.MinimumRaise = raiseBy
				for _, other := range t.Seats {
					if other != nil && other != seat && !other.Folded && !other.AllIn {
						other.Acted = false
					}
				}
			}
			t.CurrentBet = newBet
		}
		seat.Acted = true
	default:
		return errors.New("未知操作")
	}

	if t.contenderCount() == 1 {
		t.awardUncontested()
		return nil
	}
	if t.roundComplete() {
		t.advanceUntilActionOrFinish()
		return nil
	}
	t.Turn = t.nextActor(t.Turn)
	if t.Turn == -1 {
		t.advanceUntilActionOrFinish()
	}
	return nil
}

func (t *Table) advanceUntilActionOrFinish() {
	for t.Stage != StageWaiting {
		for _, seat := range t.Seats {
			if seat != nil {
				seat.Bet = 0
				seat.Acted = seat.Folded || seat.AllIn
			}
		}
		t.CurrentBet = 0
		t.MinimumRaise = t.BigBlind
		switch t.Stage {
		case StagePreflop:
			t.burn()
			t.Board = append(t.Board, t.draw(), t.draw(), t.draw())
			t.Stage = StageFlop
		case StageFlop:
			t.burn()
			t.Board = append(t.Board, t.draw())
			t.Stage = StageTurn
		case StageTurn:
			t.burn()
			t.Board = append(t.Board, t.draw())
			t.Stage = StageRiver
		case StageRiver:
			t.showdown()
			return
		}
		t.Turn = t.nextActor(t.Dealer)
		if t.Turn >= 0 {
			return
		}
	}
}

func (t *Table) showdown() {
	contributions := make([]int64, 0)
	for _, seat := range t.Seats {
		if seat != nil && seat.TotalBet > 0 {
			contributions = append(contributions, seat.TotalBet)
		}
	}
	sort.Slice(contributions, func(i, j int) bool { return contributions[i] < contributions[j] })
	levels := contributions[:0]
	for _, value := range contributions {
		if len(levels) == 0 || levels[len(levels)-1] != value {
			levels = append(levels, value)
		}
	}

	result := &HandResult{HandID: t.HandID, At: time.Now()}
	previous := int64(0)
	for _, level := range levels {
		contributors := 0
		contenders := make([]*Seat, 0)
		for _, seat := range t.Seats {
			if seat == nil || seat.TotalBet < level {
				continue
			}
			contributors++
			if !seat.Folded {
				contenders = append(contenders, seat)
			}
		}
		pot := (level - previous) * int64(contributors)
		previous = level
		if pot == 0 || len(contenders) == 0 {
			continue
		}
		best := uint64(0)
		winners := make([]*Seat, 0)
		bestName := ""
		for _, seat := range contenders {
			value := Evaluate(append(append([]Card{}, t.Board...), seat.Hole...))
			if value.Score() > best {
				best, winners, bestName = value.Score(), []*Seat{seat}, value.Name()
			} else if value.Score() == best {
				winners = append(winners, seat)
			}
		}
		share, remainder := pot/int64(len(winners)), pot%int64(len(winners))
		winnerIDs := make([]string, 0, len(winners))
		for i, winner := range winners {
			winner.Stack += share
			if int64(i) < remainder {
				winner.Stack++
			}
			winnerIDs = append(winnerIDs, winner.UserID)
		}
		result.Pots = append(result.Pots, PotResult{Amount: pot, WinnerIDs: winnerIDs, HandName: bestName})
	}
	result.Summary = "摊牌结算完成"
	t.finish(result)
}

func (t *Table) awardUncontested() {
	var winner *Seat
	for _, seat := range t.Seats {
		if seat != nil && !seat.Folded {
			winner = seat
			break
		}
	}
	pot := t.Pot()
	if winner != nil {
		winner.Stack += pot
	}
	result := &HandResult{HandID: t.HandID, At: time.Now(), Summary: "其他玩家弃牌"}
	if winner != nil {
		result.Pots = []PotResult{{Amount: pot, WinnerIDs: []string{winner.UserID}, HandName: "未摊牌"}}
	}
	t.finish(result)
}

func (t *Table) finish(result *HandResult) {
	t.LastResult = result
	t.Stage, t.Turn = StageWaiting, -1
	t.CurrentBet, t.MinimumRaise = 0, 0
	for _, seat := range t.Seats {
		if seat != nil {
			seat.Bet, seat.TotalBet = 0, 0
			seat.AllIn, seat.Acted = false, false
		}
	}
}

func (t *Table) draw() Card {
	card := t.Deck[t.NextCard]
	t.NextCard++
	return card
}

func (t *Table) burn() { _ = t.draw() }

func (t *Table) postBlind(position int, amount int64) {
	seat := t.Seats[position]
	t.commit(seat, min(amount, seat.Stack))
}

func (t *Table) commit(seat *Seat, amount int64) {
	seat.Stack -= amount
	seat.Bet += amount
	seat.TotalBet += amount
	seat.AllIn = seat.Stack == 0
}

func (t *Table) playableCount() int {
	count := 0
	for _, seat := range t.Seats {
		if seat != nil && seat.Stack > 0 {
			count++
		}
	}
	return count
}

func (t *Table) contenderCount() int {
	count := 0
	for _, seat := range t.Seats {
		if seat != nil && !seat.Folded {
			count++
		}
	}
	return count
}

func (t *Table) nextPlayable(from int) int {
	for step := 1; step <= len(t.Seats); step++ {
		pos := (from + step + len(t.Seats)) % len(t.Seats)
		if t.Seats[pos] != nil && t.Seats[pos].Stack > 0 {
			return pos
		}
	}
	return -1
}

func (t *Table) nextActor(from int) int {
	for step := 1; step <= len(t.Seats); step++ {
		pos := (from + step + len(t.Seats)) % len(t.Seats)
		seat := t.Seats[pos]
		if seat != nil && !seat.Folded && !seat.AllIn && (!seat.Acted || seat.Bet != t.CurrentBet) {
			return pos
		}
	}
	return -1
}

func (t *Table) roundComplete() bool {
	for _, seat := range t.Seats {
		if seat != nil && !seat.Folded && !seat.AllIn && (!seat.Acted || seat.Bet != t.CurrentBet) {
			return false
		}
	}
	return true
}

func min(a, b int64) int64 {
	if a < b {
		return a
	}
	return b
}

func max(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}
