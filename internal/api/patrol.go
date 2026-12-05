package api

import (
	"math"
	"sync"
	"time"

	"xvserver/internal/game"
	"xvserver/internal/session"
	"xvserver/internal/store"
)

// Auto patrol ("Remain for Training").
//
// When leaving the Hall a player may lend its avatar: other players then get
// it as an AI partner in battles (hire_helpers) and quests (hire_casts). The
// game reports the matches it won with the partners (report_win_result) and
// may thank them (thank_you_friend). When the owner comes back, the game asks
// for the results (get_training_result, then clear_training_result) and
// shows the rewards.
//
// The partners are given as character ids; the game then asks for their data
// with get_character_information / _names / _owner_information, or gets
// everything at once with pickup_characters.

// PatrolRewards are the rewards of a lent avatar. The official amounts are
// unknown; these are set in the configuration.
type PatrolRewards struct {
	ExpPerMatch   int `json:"exp_per_match"`   // each battle or quest
	ZenyPerMatch  int `json:"zeny_per_match"`  // each battle or quest
	ExpPerWin     int `json:"exp_per_win"`     // each battle won or quest cleared
	ZenyPerWin    int `json:"zeny_per_win"`    // each battle won or quest cleared
	ZenyPerThanks int `json:"zeny_per_thanks"` // each "thank you"
}

// DefaultPatrolRewards are used when the configuration gives none.
var DefaultPatrolRewards = PatrolRewards{ExpPerMatch: 500, ZenyPerMatch: 300, ExpPerWin: 500, ZenyPerWin: 300, ZenyPerThanks: 100}

// Limits of the partner requests.
const (
	maxHelpers  = 10            // partners per request
	hireTTL     = 3 * time.Hour // a hire may be reported / thanked within this time
	maxHirePerS = 64            // hires remembered per player
	// hireInterval is the least time between two hires of an avatar by the
	// same player that both count for it: a battle or a quest lasts longer,
	// and asking again and again must not earn the avatar anything.
	hireInterval = time.Minute
)

type hireKind int

const (
	hireBattle hireKind = iota
	hireQuest
	hireShown // shown in the solo city: information only
)

type hire struct {
	kind    hireKind
	at      time.Time
	won     bool
	thanked bool
}

// hires remembers, per player (uid), the partners it was given, so that only
// they can be reported or thanked, once.
type hires struct {
	mu sync.Mutex
	m  map[uint64]map[game.CharacterID]*hire
}

// add remembers that the player uid was given character id, and reports
// whether the hire counts as a battle or a quest of the avatar: not when it
// is only shown, hired again within hireInterval, or one hire too many to
// remember.
func (h *hires) add(uid uint64, id game.CharacterID, kind hireKind, now time.Time) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.m == nil {
		h.m = map[uint64]map[game.CharacterID]*hire{}
	}
	for u, m := range h.m {
		for c, x := range m {
			if now.Sub(x.at) > hireTTL {
				delete(m, c)
			}
		}
		if len(m) == 0 {
			delete(h.m, u)
		}
	}
	m := h.m[uid]
	if m == nil {
		m = map[game.CharacterID]*hire{}
		h.m[uid] = m
	}
	old, known := m[id]
	if known && old.kind != hireShown && (kind == hireShown || now.Sub(old.at) < hireInterval) {
		return false // keep the real hire
	}
	if !known && len(m) >= maxHirePerS {
		return false
	}
	m[id] = &hire{kind: kind, at: now}
	return kind != hireShown
}

// use runs fn on a recent hire of character id by uid, if there is one.
func (h *hires) use(uid uint64, id game.CharacterID, now time.Time, fn func(*hire)) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	x, ok := h.m[uid][id]
	if !ok || now.Sub(x.at) > hireTTL {
		return false
	}
	fn(x)
	return true
}

// patrol applies the auto patrol rules: avatars lent as partners, what they
// did for other players, and the rewards of their owners. The results are
// kept in the store.
type patrol struct {
	store   *store.Store
	rewards PatrolRewards
	now     func() time.Time
	hired   hires
}

// wanted bounds the partners of a request: 1 to maxHelpers.
func wanted(n int) int { return min(max(n, 1), maxHelpers) }

// hire gives the player up to n partners (favorites first) and counts a
// battle or a quest for each of them.
func (p *patrol) hire(player session.Session, n int, kind hireKind) []game.CharacterID {
	now := p.now()
	var ids []game.CharacterID
	for _, ch := range p.store.Helpers(player.Account, wanted(n)) {
		ids = append(ids, ch.ID)
		if !p.hired.add(player.UID, ch.ID, kind, now) {
			continue
		}
		p.store.AddPatrol(ch.ID, now, func(t *store.Training) {
			if kind == hireQuest {
				t.Quests++
			} else {
				t.Battles++
			}
		})
	}
	return ids
}

// lentAvatar is a partner with its data, as pickup_characters gives it.
type lentAvatar struct {
	ID      game.CharacterID
	Account game.Account `wire:"16"` // the Steam id, hex
	Record  game.Record  // as published in the Hall
}

// show gives the player up to n partners with their data, to show in the
// solo city: nothing is counted for them.
func (p *patrol) show(player session.Session, n int) []lentAvatar {
	now := p.now()
	var out []lentAvatar
	for _, ch := range p.store.Helpers(player.Account, wanted(n)) {
		acc, _, ok := p.store.Lookup(ch.ID)
		rec, valid := game.RecordOf(ch.Data)
		if !ok || !valid {
			continue
		}
		out = append(out, lentAvatar{ch.ID, acc, *rec})
		p.hired.add(player.UID, ch.ID, hireShown, now)
	}
	return out
}

// won counts a match won with partners the player was given: a win
// (battle) or a cleared quest, once per hire.
func (p *patrol) won(player session.Session, partners []game.CharacterID) {
	now := p.now()
	for _, id := range partners {
		var kind hireKind
		ok := p.hired.use(player.UID, id, now, func(h *hire) {
			if h.won || h.kind == hireShown {
				kind = hireShown
				return
			}
			h.won, kind = true, h.kind
		})
		if !ok || kind == hireShown {
			continue
		}
		p.store.AddPatrol(id, now, func(t *store.Training) {
			if kind == hireQuest {
				t.Successes++
			} else {
				t.Wins++
			}
		})
	}
}

// thank counts a "thank you" for a partner the player was given, once.
func (p *patrol) thank(player session.Session, partner game.CharacterID) {
	now := p.now()
	thank := false
	p.hired.use(player.UID, partner, now, func(h *hire) {
		thank, h.thanked = !h.thanked, true
	})
	if thank {
		p.store.AddPatrol(partner, now, func(t *store.Training) { t.Thanks++ })
	}
}

// isPartner reports whether the player was given character id recently.
func (p *patrol) isPartner(player session.Session, id game.CharacterID) bool {
	return p.hired.use(player.UID, id, p.now(), func(*hire) {})
}

// patrolBonus is what a lent avatar earned. The game reads the counts as
// 16-bit values.
type patrolBonus struct {
	BonusItems        []bonusItem `json:"bonusItems"` // none
	Exp               int         `json:"exp"`
	ThankYouCount     int         `json:"thankYouCount"`
	Time              int64       `json:"time"` // start of the patrol, Unix ms
	TotalBattleCount  int         `json:"totalBattleCount"`
	TotalQuestCount   int         `json:"totalQuestCount"`
	TotalSuccessCount int         `json:"totalSuccessCount"`
	TotalWinCount     int         `json:"totalWinCount"`
	Zeny              int         `json:"zeny"`
}

type bonusItem struct {
	ItemType int `json:"itemType"`
	ItemID   int `json:"itemID"`
}

// bonusOf computes the rewards of a patrol: per battle or quest, per win and
// per "thank you" (32-bit amounts, 16-bit counts).
func bonusOf(t store.Training, r PatrolRewards, now time.Time) patrolBonus {
	matches, wins := t.Battles+t.Quests, t.Wins+t.Successes
	since := t.Since
	if since <= 0 {
		since = now.UnixMilli()
	}
	return patrolBonus{
		BonusItems:        []bonusItem{},
		Exp:               min(max(matches*r.ExpPerMatch+wins*r.ExpPerWin, 0), math.MaxInt32),
		ThankYouCount:     t.Thanks,
		Time:              since,
		TotalBattleCount:  min(t.Battles, math.MaxUint16),
		TotalQuestCount:   min(t.Quests, math.MaxUint16),
		TotalSuccessCount: min(t.Successes, math.MaxUint16),
		TotalWinCount:     min(t.Wins, math.MaxUint16),
		Zeny:              min(max(matches*r.ZenyPerMatch+wins*r.ZenyPerWin+t.Thanks*r.ZenyPerThanks, 0), math.MaxInt32),
	}
}

// result returns what the avatar of a slot of the account earned since it
// was last collected; nil when nothing happened.
func (p *patrol) result(acc game.Account, slot int) *patrolBonus {
	ch, ok := p.store.Patrol(acc, slot)
	if !ok || ch.Patrol.Empty() {
		return nil
	}
	b := bonusOf(ch.Patrol, p.rewards, p.now())
	return &b
}

// collect starts a new patrol for the avatar of a slot: its rewards were
// given.
func (p *patrol) collect(acc game.Account, slot int) {
	p.store.ClearPatrol(acc, slot, p.now())
}

// partnerList is the answer of hire_helpers: the partners' character ids.
type partnerList struct {
	Partners []game.CharacterID
}

// questPartners is the answer of hire_casts.
type questPartners struct {
	Partners []game.CharacterID
	Others   []game.CharacterID // a second list, always empty
}

// partners gives the player battle or quest partners. They are introduced
// to the player, who may add them to its favorites.
func (s *Server) partners(c *ctx, kind hireKind) []game.CharacterID {
	player := s.player(c)
	ids := s.patrol.hire(player, c.number("count"), kind)
	s.sessions.Introduce(player.Account, ids...)
	return ids
}

// hireHelpers: hire_helpers/<count>/... gives battle partners.
func (s *Server) hireHelpers(c *ctx) (any, error) {
	return bin(partnerList{s.partners(c, hireBattle)}), nil
}

// hireCasts: hire_casts/.../<count>/... gives quest partners.
func (s *Server) hireCasts(c *ctx) (any, error) {
	return bin(questPartners{Partners: s.partners(c, hireQuest)}), nil
}

// pickupCharacters: pickup_characters/<count> gives partners with all their
// data, shown in the solo city; they are introduced to the player too.
func (s *Server) pickupCharacters(c *ctx) (any, error) {
	player := s.player(c)
	shown := s.patrol.show(player, c.number("count"))
	for _, a := range shown {
		s.sessions.Introduce(player.Account, a.ID)
	}
	return bin(list[lentAvatar]{shown}), nil
}

// winReport is the body of report_win_result: the partners of a match won
// (purpose 1: a parallel quest).
type winReport struct {
	Helpers []game.CharacterID `json:"helpers"`
	Purpose int                `json:"purpose"`
}

// reportWinResult: a match won with partners (at most maxHelpers).
func (s *Server) reportWinResult(c *ctx) (any, error) {
	var req winReport
	c.decode(&req) // a body that cannot be read reports nothing
	partners := req.Helpers[:min(len(req.Helpers), maxHelpers)]
	s.patrol.won(s.player(c), partners)
	s.debugf("[api] report_win_result: %d partner(s), purpose %d", len(partners), req.Purpose)
	return done{}, nil
}

// thankYouFriend: thank_you_friend/<partner>, a partner thanked.
func (s *Server) thankYouFriend(c *ctx) (any, error) {
	if id, ok := c.character("partner"); ok {
		s.patrol.thank(s.player(c), id)
	}
	return done{}, nil
}

// trainingResult is the answer of get_training_result: no bonus when
// nothing happened.
type trainingResult struct {
	Bonus *patrolBonus `json:"bonus,omitempty"`
}

// getTrainingResult: get_training_result/<slot>, the rewards of the avatar.
func (s *Server) getTrainingResult(c *ctx) (any, error) {
	player := s.player(c)
	bonus := s.patrol.result(player.Account, c.number("slot"))
	if bonus != nil {
		s.debugf("[api] uid=%d patrol rewards: %d exp, %d zeny", player.UID, bonus.Exp, bonus.Zeny)
	}
	return trainingResult{bonus}, nil
}

// clearTrainingResult: clear_training_result/<slot>, the rewards were
// collected.
func (s *Server) clearTrainingResult(c *ctx) (any, error) {
	s.patrol.collect(s.player(c).Account, c.number("slot"))
	return done{}, nil
}
