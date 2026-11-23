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
	Ready    bool   `json:"ready,omitempty"`
}

type PotResult struct {
	Amount    int64    `json:"amount"`
	WinnerIDs []string `json:"winner_ids"`
	HandName  string   `json:"hand_name"`
	// Uncalled marks money that nobody could match and that went straight back
	// to the player who put it in. It is not a won pot: the settlement shows it
	// as a refund, and no winning hand is claimed for it.
	Uncalled bool `json:"uncalled,omitempty"`
}

// Reveal decisions for the winning hand at the end of a settled pot.
const (
	RevealPending = "pending"
	RevealShow    = "show"
	RevealMuck    = "muck"
)

// Reveal is the winning hand kept for the settlement overlay. The winner alone
// decides whether it may be shown to the table, so Hole is only serialised to
// the winner and to everyone once Decision is RevealShow.
type Reveal struct {
	UserID   string `json:"user_id"`
	Name     string `json:"name,omitempty"`
	Hole     []Card `json:"hole,omitempty"`
	HandName string `json:"hand_name,omitempty"`
	Decision string `json:"decision"`
}

type HandResult struct {
	HandID  string      `json:"hand_id"`
	Pots    []PotResult `json:"pots"`
	Summary string      `json:"summary"`
	At      time.Time   `json:"at"`
	// BustedIDs lists the players whose stack reached zero during this hand.
	// Their seats are released as soon as the hand settles, so a broke member
	// never holds a seat that cannot post a blind.
	BustedIDs []string `json:"busted_ids,omitempty"`
	// Reveals holds the winning hands; each winner decides whether to show.
	Reveals []Reveal `json:"reveals,omitempty"`
}

type Table struct {
	ID            string      `json:"id"`
	Name          string      `json:"name"`
	SmallBlind    int64       `json:"small_blind"`
	BigBlind      int64       `json:"big_blind"`
	Seats         []*Seat     `json:"seats"`
	Dealer        int         `json:"dealer"`
	Turn          int         `json:"turn"`
	Stage         Stage       `json:"stage"`
	Board         []Card      `json:"board"`
	CurrentBet    int64       `json:"current_bet"`
	MinimumRaise  int64       `json:"minimum_raise"`
	HandID        string      `json:"hand_id,omitempty"`
	LastResult    *HandResult `json:"last_result,omitempty"`
	Deck          []Card      `json:"deck,omitempty"`
	NextCard      int         `json:"next_card,omitempty"`
	ReadyDeadline time.Time   `json:"ready_deadline,omitempty"`
	// TurnDeadline is when the player on turn loses the hand for not acting.
	// It is armed every time the turn moves and cleared while no seat is on
	// turn, so a single idler can never stall the whole table.
	TurnDeadline time.Time       `json:"turn_deadline,omitempty"`
	Dismissals   map[string]bool `json:"dismissals,omitempty"`
}

const ReadyWindow = 30 * time.Second

// TurnTimeout is how long a player may sit on their action before the room
// folds the hand for them.
const TurnTimeout = 60 * time.Second

// Syncing the clock from the table itself keeps every caller honest: whoever
// moves the turn gets a fresh deadline without having to remember to set it.
func (t *Table) syncTurnClock(now time.Time) {
	if t.Stage == StageWaiting || t.Turn < 0 || t.Turn >= len(t.Seats) || t.Seats[t.Turn] == nil {
		t.TurnDeadline = time.Time{}
		return
	}
	t.TurnDeadline = now.Add(TurnTimeout)
}

// ExpiredTurn reports whether the player on turn has run out of time.
func (t *Table) ExpiredTurn(now time.Time) (string, bool) {
	if t.Stage == StageWaiting || t.TurnDeadline.IsZero() || t.Turn < 0 {
		return "", false
	}
	if now.Before(t.TurnDeadline) {
		return "", false
	}
	if t.Turn >= len(t.Seats) || t.Seats[t.Turn] == nil {
		return "", false
	}
	return t.Seats[t.Turn].UserID, true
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

// Join seats the member in the lowest free seat and puts the stack they bring
// from their wallet in front of them. Seat selection is deliberately not a
// member decision: rooms are joined as a whole, not seat by seat.
func (t *Table) Join(userID, name string, stack int64) (int, error) {
	if t.Stage != StageWaiting {
		return -1, errors.New("只能在两手牌之间入座")
	}
	for _, seat := range t.Seats {
		if seat != nil && seat.UserID == userID {
			return -1, errors.New("用户已经在本桌")
		}
	}
	if stack <= 0 {
		return -1, errors.New("没有可带上牌桌的筹码")
	}
	for position, seat := range t.Seats {
		if seat != nil {
			continue
		}
		t.Seats[position] = &Seat{UserID: userID, Name: name, Position: position, Stack: stack}
		return position, nil
	}
	return -1, errors.New("牌桌已满")
}

func (t *Table) Leave(userID string) (int64, error) {
	if t.Stage != StageWaiting {
		return 0, errors.New("一手牌进行中，暂时不能离桌")
	}
	for i, seat := range t.Seats {
		if seat != nil && seat.UserID == userID {
			stack := seat.Stack
			t.Seats[i] = nil
			if t.readyCount() < 3 {
				t.ReadyDeadline = time.Time{}
			}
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
	t.ReadyDeadline = time.Time{}
	t.Dismissals = nil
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
		seat.Ready = false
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
	t.syncTurnClock(time.Now())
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
		ceiling := t.betCeiling(seat)
		if ceiling <= t.CurrentBet {
			return errors.New("对手已经全下，只能跟注或弃牌")
		}
		if amount > ceiling {
			return fmt.Errorf("最多下注到 %d：再多的筹码没有人能跟", ceiling)
		}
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
		// A shove is capped at the deepest opponent: everything above that
		// would be handed back at settlement anyway, so it never leaves the
		// stack in the first place.
		newBet := min(seat.Bet+seat.Stack, t.betCeiling(seat))
		add := newBet - seat.Bet
		if add <= 0 {
			return errors.New("对手已经全下，只能跟注或弃牌")
		}
		raiseBy := newBet - t.CurrentBet
		t.commit(seat, add)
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
		t.syncTurnClock(time.Now())
		return nil
	}
	if t.roundComplete() {
		t.advanceUntilActionOrFinish()
		t.syncTurnClock(time.Now())
		return nil
	}
	t.Turn = t.nextActor(t.Turn)
	if t.Turn == -1 {
		t.advanceUntilActionOrFinish()
	}
	t.syncTurnClock(time.Now())
	return nil
}

// FoldExpired folds the hand of the player who let the turn clock run out and
// reports whose seat was folded, so the caller can log it.
func (t *Table) FoldExpired(now time.Time) (string, bool) {
	userID, expired := t.ExpiredTurn(now)
	if !expired {
		return "", false
	}
	if err := t.Act(userID, "fold", 0); err != nil {
		return "", false
	}
	return userID, true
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
		if pot == 0 {
			continue
		}
		// Only one player reached this level, so nobody could match that slice
		// of the betting. It is not a pot to win: it goes back to whoever put
		// it in, whether or not they are still in the hand. Treating it as a
		// normal pot made a short all-in look like it had been topped up.
		if contributors == 1 {
			if sole := t.seatAtLevel(level); sole != nil {
				sole.Stack += pot
				result.Pots = append(result.Pots, PotResult{
					Amount: pot, WinnerIDs: []string{sole.UserID},
					HandName: "退回未跟注", Uncalled: true,
				})
			}
			continue
		}
		if len(contenders) == 0 {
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

// seatAtLevel finds the player who put in at least this much. It is only used
// for a betting level that had a single contributor, so the first match is the
// only match.
func (t *Table) seatAtLevel(level int64) *Seat {
	for _, seat := range t.Seats {
		if seat != nil && seat.TotalBet >= level {
			return seat
		}
	}
	return nil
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
	result.Reveals = t.winnerReveals(result)
	t.LastResult = result
	t.Stage, t.Turn = StageWaiting, -1
	t.TurnDeadline = time.Time{}
	t.CurrentBet, t.MinimumRaise = 0, 0
	t.Dismissals = map[string]bool{}
	// A settled table shows no cards at all: the board and both holes are gone
	// before the next hand, and any winning hand only appears in the overlay
	// that its owner chooses to show.
	t.Board = nil
	for i, seat := range t.Seats {
		if seat == nil {
			continue
		}
		seat.Bet, seat.TotalBet = 0, 0
		seat.AllIn, seat.Acted = false, false
		seat.Hole = nil
		// A member with no chips left cannot be dealt into the next hand, and
		// leaving the seat occupied would strand a seat the room can never use.
		// Release it now; the seat is theirs again only after they buy in anew.
		if seat.Stack <= 0 {
			result.BustedIDs = append(result.BustedIDs, seat.UserID)
			t.Seats[i] = nil
		}
	}
	if t.Dealer >= 0 && t.Dealer < len(t.Seats) && t.Seats[t.Dealer] == nil {
		t.Dealer = t.previousPlayable(t.Dealer)
	}
}

// winnerReveals snapshots every winning hand while the seats still hold cards.
func (t *Table) winnerReveals(result *HandResult) []Reveal {
	seen := make(map[string]bool, len(result.Pots))
	reveals := make([]Reveal, 0, len(result.Pots))
	for _, pot := range result.Pots {
		// An uncalled slice is a refund, not a won pot, so it never asks its
		// owner to show a hand.
		if pot.Uncalled {
			continue
		}
		for _, userID := range pot.WinnerIDs {
			if seen[userID] {
				continue
			}
			seat := t.seatOf(userID)
			if seat == nil {
				continue
			}
			seen[userID] = true
			reveals = append(reveals, Reveal{
				UserID: userID, Name: seat.Name, Hole: append([]Card(nil), seat.Hole...),
				HandName: pot.HandName, Decision: RevealPending,
			})
		}
	}
	return reveals
}

// Reveal records the winner's choice. Only the owner of a winning hand may act,
// and each hand accepts a single decision.
func (t *Table) Reveal(userID string, show bool) error {
	if t.Stage != StageWaiting || t.LastResult == nil {
		return errors.New("当前没有等待亮牌的牌局")
	}
	for i := range t.LastResult.Reveals {
		reveal := &t.LastResult.Reveals[i]
		if reveal.UserID != userID {
			continue
		}
		if reveal.Decision != RevealPending {
			return errors.New("已经选择过了")
		}
		if show {
			reveal.Decision = RevealShow
		} else {
			reveal.Decision = RevealMuck
		}
		return nil
	}
	return errors.New("只有本手赢家可以决定是否亮牌")
}

// Dismiss marks that a member closed the settlement overlay for the last hand.
func (t *Table) Dismiss(userID string) error {
	if t.Stage != StageWaiting || t.LastResult == nil {
		return errors.New("当前没有待关闭的结算")
	}
	if t.seatOf(userID) == nil {
		return errors.New("你不在本桌")
	}
	if t.Dismissals == nil {
		t.Dismissals = map[string]bool{}
	}
	t.Dismissals[userID] = true
	return nil
}

// Prepare marks a seated player ready for the next hand.
func (t *Table) Prepare(userID string, now time.Time) error {
	if t.Stage != StageWaiting {
		return errors.New("牌局已经开始")
	}
	seat := t.seatOf(userID)
	if seat == nil || seat.Stack <= 0 {
		return errors.New("你不在本桌")
	}
	seat.Ready = true
	ready := t.readyCount()
	if ready >= 3 && ready < t.playableCount() && t.ReadyDeadline.IsZero() {
		t.ReadyDeadline = now.Add(ReadyWindow)
	}
	return nil
}

func (t *Table) ReadyToStart(now time.Time) bool {
	if t.Stage != StageWaiting || t.playableCount() < 2 {
		return false
	}
	ready := t.readyCount()
	return ready == t.playableCount() ||
		(ready >= 3 && !t.ReadyDeadline.IsZero() && !now.Before(t.ReadyDeadline))
}

func (t *Table) readyCount() int {
	ready := 0
	for _, seat := range t.Seats {
		if seat != nil && seat.Stack > 0 && seat.Ready {
			ready++
		}
	}
	return ready
}

func (t *Table) seatOf(userID string) *Seat {
	for _, seat := range t.Seats {
		if seat != nil && seat.UserID == userID {
			return seat
		}
	}
	return nil
}

// previousPlayable walks backwards from a seat index that may now be empty, so
// the dealer button stays attached to a real player after a bust.
func (t *Table) previousPlayable(from int) int {
	for step := 1; step <= len(t.Seats); step++ {
		pos := (from - step + len(t.Seats)) % len(t.Seats)
		if t.Seats[pos] != nil && t.Seats[pos].Stack > 0 {
			return pos
		}
	}
	return -1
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

// betCeiling is the largest total this seat may hold in front of it this
// round: whatever the deepest player still contesting the pot can match. With
// two players and one already all-in, that ceiling is exactly the all-in
// amount, so the survivor can only call or fold. With more seats the ceiling
// stays live as long as somebody deeper is still betting.
func (t *Table) betCeiling(seat *Seat) int64 {
	ceiling := seat.Bet
	for _, other := range t.Seats {
		if other == nil || other == seat || other.Folded {
			continue
		}
		if total := other.Bet + other.Stack; total > ceiling {
			ceiling = total
		}
	}
	return ceiling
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
