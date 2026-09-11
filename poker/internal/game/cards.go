package game

import (
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"math/big"
	"sort"
)

type Suit uint8

const (
	Clubs Suit = iota
	Diamonds
	Hearts
	Spades
)

type Card struct {
	Rank uint8 `json:"rank"`
	Suit Suit  `json:"suit"`
}

func (c Card) String() string {
	ranks := "--23456789TJQKA"
	suits := "cdhs"
	if c.Rank < 2 || c.Rank > 14 || c.Suit > Spades {
		return "??"
	}
	return string([]byte{ranks[c.Rank], suits[c.Suit]})
}

func NewDeck() []Card {
	deck := make([]Card, 0, 52)
	for suit := Clubs; suit <= Spades; suit++ {
		for rank := uint8(2); rank <= 14; rank++ {
			deck = append(deck, Card{Rank: rank, Suit: suit})
		}
	}
	return deck
}

func Shuffle(deck []Card) error {
	for i := len(deck) - 1; i > 0; i-- {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(i+1)))
		if err != nil {
			return fmt.Errorf("secure shuffle: %w", err)
		}
		deck[i], deck[n.Int64()] = deck[n.Int64()], deck[i]
	}
	return nil
}

type HandValue struct {
	Category uint8    `json:"category"`
	Ranks    [5]uint8 `json:"ranks"`
}

func (v HandValue) Score() uint64 {
	var score = uint64(v.Category)
	for _, rank := range v.Ranks {
		score = score*15 + uint64(rank)
	}
	return score
}

func (v HandValue) Name() string {
	names := [...]string{"高牌", "一对", "两对", "三条", "顺子", "同花", "葫芦", "四条", "同花顺"}
	if int(v.Category) >= len(names) {
		return "未知"
	}
	return names[v.Category]
}

// Evaluate returns the strongest five-card value from 5 to 7 cards.
func Evaluate(cards []Card) HandValue {
	if len(cards) < 5 || len(cards) > 7 {
		return HandValue{}
	}
	best := HandValue{}
	for a := 0; a < len(cards)-4; a++ {
		for b := a + 1; b < len(cards)-3; b++ {
			for c := b + 1; c < len(cards)-2; c++ {
				for d := c + 1; d < len(cards)-1; d++ {
					for e := d + 1; e < len(cards); e++ {
						value := evaluateFive([5]Card{cards[a], cards[b], cards[c], cards[d], cards[e]})
						if value.Score() > best.Score() {
							best = value
						}
					}
				}
			}
		}
	}
	return best
}

func evaluateFive(cards [5]Card) HandValue {
	counts := map[uint8]int{}
	suits := map[Suit]int{}
	for _, card := range cards {
		counts[card.Rank]++
		suits[card.Suit]++
	}

	unique := make([]int, 0, len(counts))
	for rank := range counts {
		unique = append(unique, int(rank))
	}
	sort.Sort(sort.Reverse(sort.IntSlice(unique)))
	straightHigh := uint8(0)
	if len(unique) == 5 {
		if unique[0]-unique[4] == 4 {
			straightHigh = uint8(unique[0])
		} else if unique[0] == 14 && unique[1] == 5 && unique[4] == 2 {
			straightHigh = 5
		}
	}
	flush := len(suits) == 1
	if flush && straightHigh > 0 {
		return HandValue{Category: 8, Ranks: [5]uint8{straightHigh}}
	}

	type group struct{ count, rank int }
	groups := make([]group, 0, len(counts))
	for rank, count := range counts {
		groups = append(groups, group{count: count, rank: int(rank)})
	}
	sort.Slice(groups, func(i, j int) bool {
		if groups[i].count != groups[j].count {
			return groups[i].count > groups[j].count
		}
		return groups[i].rank > groups[j].rank
	})

	var ranks [5]uint8
	switch {
	case groups[0].count == 4:
		ranks[0], ranks[1] = uint8(groups[0].rank), uint8(groups[1].rank)
		return HandValue{Category: 7, Ranks: ranks}
	case groups[0].count == 3 && groups[1].count == 2:
		ranks[0], ranks[1] = uint8(groups[0].rank), uint8(groups[1].rank)
		return HandValue{Category: 6, Ranks: ranks}
	case flush:
		return HandValue{Category: 5, Ranks: descendingRanks(counts)}
	case straightHigh > 0:
		return HandValue{Category: 4, Ranks: [5]uint8{straightHigh}}
	case groups[0].count == 3:
		ranks[0] = uint8(groups[0].rank)
		idx := 1
		for _, g := range groups[1:] {
			ranks[idx] = uint8(g.rank)
			idx++
		}
		return HandValue{Category: 3, Ranks: ranks}
	case groups[0].count == 2 && groups[1].count == 2:
		ranks[0], ranks[1], ranks[2] = uint8(groups[0].rank), uint8(groups[1].rank), uint8(groups[2].rank)
		return HandValue{Category: 2, Ranks: ranks}
	case groups[0].count == 2:
		ranks[0] = uint8(groups[0].rank)
		idx := 1
		for _, g := range groups[1:] {
			ranks[idx] = uint8(g.rank)
			idx++
		}
		return HandValue{Category: 1, Ranks: ranks}
	default:
		return HandValue{Category: 0, Ranks: descendingRanks(counts)}
	}
}

func descendingRanks(counts map[uint8]int) [5]uint8 {
	var out [5]uint8
	keys := make([]int, 0, len(counts))
	for rank := range counts {
		keys = append(keys, int(rank))
	}
	sort.Sort(sort.Reverse(sort.IntSlice(keys)))
	idx := 0
	for _, rank := range keys {
		for n := 0; n < counts[uint8(rank)]; n++ {
			out[idx] = uint8(rank)
			idx++
		}
	}
	return out
}

func randomID(prefix string) string {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		binary.BigEndian.PutUint64(raw[:], uint64(len(prefix)))
	}
	return fmt.Sprintf("%s_%x", prefix, raw)
}
