// Package store keeps the persistent state of the server in a single JSON
// file. It only stores what the game or the admin page needs back (the list
// is in the README, "Stored data"): the Steam account id (the account key),
// the characters (names, races and Hall records shown to other players),
// play records, favorites, gifts and the auto patrol.
// No IP address, token, Steam ticket or other personal data is written.
package store

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"log"
	mrand "math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"time"

	"xvserver/internal/game"
)

// Character is one avatar slot of an account.
type Character struct {
	Slot int              `json:"slot"`
	ID   game.CharacterID `json:"cid"`
	Name string           `json:"name,omitempty"`
	Race int              `json:"race"`
	// Data is the last character record published in the Hall (98 bytes:
	// appearance, equipment, skills, stats), lent to other players as an AI
	// partner while the player is away ("auto patrol").
	Data []byte `json:"data,omitempty"`
	// NoPatrol: the player chose not to lend the avatar when leaving.
	NoPatrol bool     `json:"no_patrol,omitempty"`
	Patrol   Training `json:"patrol,omitzero"`
}

// Favorite describes the character as the game lists a favorite player.
func (c Character) Favorite() game.FavoriteEntry {
	race := uint8(game.UnknownRace)
	if c.Race >= 0 && c.Race < game.UnknownRace {
		race = uint8(c.Race)
	}
	return game.FavoriteEntry{ID: c.ID, Name: c.Name, Race: race, Level: game.Level(c.Data)}
}

// Training is what an avatar did for other players since its owner last
// collected the rewards.
type Training struct {
	Since     int64 `json:"since"` // Unix ms
	Battles   int   `json:"battles,omitempty"`
	Wins      int   `json:"wins,omitempty"`
	Quests    int   `json:"quests,omitempty"`
	Successes int   `json:"successes,omitempty"`
	Thanks    int   `json:"thanks,omitempty"`
}

// Empty reports whether nothing happened.
func (t Training) Empty() bool {
	return t.Battles == 0 && t.Wins == 0 && t.Quests == 0 && t.Successes == 0 && t.Thanks == 0
}

// User is a Steam account seen by the server.
type User struct {
	Account    game.Account          `json:"steam_id"`
	UID        uint64                `json:"uid"`
	StorageID  uint64                `json:"storage_id"`
	Characters map[string]*Character `json:"characters,omitempty"` // key: slot
	PlayRecord json.RawMessage       `json:"play_record,omitempty"`
	Favorites  []game.CharacterID    `json:"favorites,omitempty"`
	Gifts      []game.Gift           `json:"gifts,omitempty"` // gift box
	// SystemGifts are the gifts of the server (admin page), in a second box.
	SystemGifts []game.Gift    `json:"system_gifts,omitempty"`
	GiftsSent   []game.GiftLog `json:"gifts_sent,omitempty"`
	GiftsRecv   []game.GiftLog `json:"gifts_received,omitempty"`
}

// clone returns a deep copy, safe to read without the store lock.
func (u *User) clone() *User {
	c := *u
	c.Characters = make(map[string]*Character, len(u.Characters))
	for k, v := range u.Characters {
		cv := *v
		c.Characters[k] = &cv
	}
	c.PlayRecord = append(json.RawMessage(nil), u.PlayRecord...)
	c.Favorites = slices.Clone(u.Favorites)
	c.Gifts = slices.Clone(u.Gifts)
	c.SystemGifts = slices.Clone(u.SystemGifts)
	c.GiftsSent = slices.Clone(u.GiftsSent)
	c.GiftsRecv = slices.Clone(u.GiftsRecv)
	return &c
}

type state struct {
	NextUID  uint64 `json:"next_uid"`
	NextGift uint64 `json:"next_gift,omitempty"`
	// Key derives the account codes of the admin page (hex, random).
	Key string `json:"key,omitempty"`
	// News are the announcements published from the admin page.
	News []Notice `json:"news,omitempty"`
	// GiftItems are the items players gave each other (numbers only, not
	// linked to any player): known-good items for system gifts.
	GiftItems []game.Item            `json:"gift_items,omitempty"`
	Users     map[game.Account]*User `json:"users"`
}

// Store is a thread-safe JSON-backed store.
type Store struct {
	mu       sync.Mutex
	path     string
	st       state
	key      []byte                            // account code key (st.Key)
	accounts map[game.CharacterID]game.Account // the account of each character
	dirty    bool
	stop     chan struct{}
}

// Open loads (or creates) the store file.
func Open(path string) (*Store, error) {
	s := &Store{path: path, st: state{NextUID: 1, Users: map[game.Account]*User{}},
		accounts: map[game.CharacterID]game.Account{}, stop: make(chan struct{})}
	b, err := os.ReadFile(path)
	if err == nil {
		if err := json.Unmarshal(b, &s.st); err != nil {
			return nil, err
		}
		if s.st.Users == nil {
			s.st.Users = map[game.Account]*User{}
		}
		now := time.Now()
		for acc, u := range s.st.Users {
			s.normalize(u)
			pruneGifts(u, now) // expired gifts and history
			for _, c := range u.Characters {
				s.accounts[c.ID] = acc
			}
		}
		// The file as it was at this start is kept beside it: one copy to
		// go back to, replaced at the next start.
		if err := os.WriteFile(path+".bak", b, 0o600); err != nil {
			log.Printf("[store] no backup of %s: %v", path, err)
		}
		s.dirty = true // rewrite with the current (minimal) schema: fields no longer kept are dropped
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	if s.key, _ = hex.DecodeString(s.st.Key); len(s.key) != 32 {
		s.key = make([]byte, 32)
		rand.Read(s.key)
		s.st.Key = hex.EncodeToString(s.key)
		s.dirty = true
	}
	go s.flushLoop()
	return s, nil
}

func (s *Store) normalize(u *User) {
	if u.Characters == nil {
		u.Characters = map[string]*Character{}
	}
}

// flushLoop saves the changes every two seconds. A failure (disk full...)
// is reported once; the changes stay in memory and are saved as soon as it
// works again.
func (s *Store) flushLoop() {
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	failing := false
	for {
		select {
		case <-t.C:
			err := s.Flush()
			if err != nil && !failing {
				log.Printf("[store] cannot save %s: %v (the changes are kept in memory and saved when it works again)", s.path, err)
			} else if err == nil && failing {
				log.Printf("[store] %s saved again", s.path)
			}
			failing = err != nil
		case <-s.stop:
			return
		}
	}
}

// Close flushes and stops the background writer.
func (s *Store) Close() error {
	close(s.stop)
	return s.Flush()
}

// Flush writes the store to disk if it changed (mode 0600). After a
// failure the store still counts as changed: the next Flush tries again.
func (s *Store) Flush() error {
	s.mu.Lock()
	if !s.dirty {
		s.mu.Unlock()
		return nil
	}
	b, err := json.MarshalIndent(&s.st, "", "  ")
	s.dirty = false
	s.mu.Unlock()
	if err == nil {
		err = s.write(b)
	}
	if err != nil {
		s.mu.Lock()
		s.dirty = true
		s.mu.Unlock()
	}
	return err
}

// write replaces the file with b: written beside it, forced to the disk,
// then renamed over it, so that a crash or a full disk never leaves half a
// file.
func (s *Store) write(b []byte) error {
	if dir := filepath.Dir(s.path); dir != "" {
		os.MkdirAll(dir, 0o700)
	}
	tmp := s.path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, s.path)
}

// Update runs fn with the user of an account (created if needed) under the
// store lock and returns a copy of the result.
func (s *Store) Update(acc game.Account, fn func(u *User)) *User {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.st.Users[acc]
	if !ok {
		u = &User{Account: acc, UID: s.st.NextUID}
		s.st.NextUID++
		s.st.Users[acc] = u
		s.dirty = true
	}
	s.normalize(u)
	if fn != nil {
		fn(u)
		for _, c := range u.Characters {
			s.accounts[c.ID] = acc
		}
		s.dirty = true
	}
	return u.clone()
}

// Get returns a copy of the user of an account, if known.
func (s *Store) Get(acc game.Account) (*User, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.st.Users[acc]
	if !ok {
		return nil, false
	}
	return u.clone(), true
}

// ByCharacter finds a character and the user owning it.
func (s *Store) ByCharacter(id game.CharacterID) (*User, *Character, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, c := s.character(id)
	if c == nil {
		return nil, nil, false
	}
	cc := *c
	return u.clone(), &cc, true
}

// MaxFavorites bounds the favorite list of an account.
const MaxFavorites = 100

// AddFavorite adds character id to the favorites of an account. met tells
// that the server presented the character to the player in its session (a
// player of its Hall, a partner it was given); otherwise only a player it
// exchanged gifts with can be added: a favorite gives the account of its
// player, which nobody must get for a stranger. It also fails for an
// unknown account or character, a character of the account itself and a
// full list.
func (s *Store) AddFavorite(acc game.Account, id game.CharacterID, met bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.st.Users[acc]
	account, known := s.accounts[id]
	if !ok || !known || account == acc {
		return false
	}
	if slices.Contains(u.Favorites, id) {
		return true
	}
	if len(u.Favorites) >= MaxFavorites || !(met || exchangedGifts(u, id)) {
		return false
	}
	u.Favorites = append(u.Favorites, id)
	s.dirty = true
	return true
}

// RemoveFavorite removes character id from the favorites of an account.
func (s *Store) RemoveFavorite(acc game.Account, id game.CharacterID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.st.Users[acc]
	if !ok {
		return false
	}
	if i := slices.Index(u.Favorites, id); i >= 0 {
		u.Favorites = slices.Delete(u.Favorites, i, i+1)
		s.dirty = true
	}
	return true
}

// FavoriteCharacters returns the favorite characters of an account that
// still exist.
func (s *Store) FavoriteCharacters(acc game.Account) []Character {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.st.Users[acc]
	if !ok {
		return nil
	}
	var out []Character
	for _, id := range u.Favorites {
		if _, c := s.character(id); c != nil {
			out = append(out, *c)
		}
	}
	return out
}

// Gift limits: the game shows a gift for 30 days; a box holds MaxGifts
// gifts, at most MaxGiftsFrom of them from the same player; each history
// keeps the last MaxGiftLog lines of the last 30 days.
const (
	GiftLifetime = 30 * 24 * time.Hour
	MaxGifts     = 100
	MaxGiftsFrom = 10
	MaxGiftLog   = 50
)

// pruneGifts drops the expired gifts of a user and the history lines of the
// same age: the server keeps no older trace of who gave what to whom.
func pruneGifts(u *User, now time.Time) {
	limit := now.Add(-GiftLifetime).UnixMilli()
	expired := func(g game.Gift) bool { return g.SentAt < limit }
	u.Gifts = slices.DeleteFunc(u.Gifts, expired)
	u.SystemGifts = slices.DeleteFunc(u.SystemGifts, expired)
	old := func(e game.GiftLog) bool { return e.At < limit }
	u.GiftsSent = slices.DeleteFunc(u.GiftsSent, old)
	u.GiftsRecv = slices.DeleteFunc(u.GiftsRecv, old)
}

func appendLog(l []game.GiftLog, e game.GiftLog) []game.GiftLog {
	l = append(l, e)
	if len(l) > MaxGiftLog {
		l = slices.Delete(l, 0, len(l)-MaxGiftLog)
	}
	return l
}

// SendGift puts count items from character from (of account acc) in the
// box of the account owning character to. It fails for an unknown sender or
// recipient, a gift to one's own account, an empty gift and a full box.
func (s *Store) SendGift(acc game.Account, from, to game.CharacterID, item game.Item, count uint8, now time.Time) (game.Gift, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	su, ok := s.st.Users[acc]
	if !ok || s.accounts[from] != acc || count == 0 {
		return game.Gift{}, false
	}
	recipient, ok := s.accounts[to]
	ru := s.st.Users[recipient]
	if !ok || ru == nil || recipient == acc {
		return game.Gift{}, false
	}
	pruneGifts(ru, now)
	fromSender := 0
	for _, g := range ru.Gifts {
		if g.From == from {
			fromSender++
		}
	}
	if len(ru.Gifts) >= MaxGifts || fromSender >= MaxGiftsFrom {
		return game.Gift{}, false
	}
	s.st.NextGift++
	g := game.Gift{ID: s.st.NextGift, From: from, SentAt: now.UnixMilli(), Item: item, Count: count}
	ru.Gifts = append(ru.Gifts, g)
	su.GiftsSent = appendLog(su.GiftsSent, game.GiftLog{Character: to, At: g.SentAt, Gift: g.ID})
	ru.GiftsRecv = appendLog(ru.GiftsRecv, game.GiftLog{Character: from, At: g.SentAt, Gift: g.ID})
	s.noteItem(item)
	s.dirty = true
	return g, true
}

// The two gift boxes of an account: gifts of players, and of the server.
func playerBox(u *User) *[]game.Gift { return &u.Gifts }
func systemBox(u *User) *[]game.Gift { return &u.SystemGifts }

// Gifts returns the gift box of an account (expired gifts removed).
func (s *Store) Gifts(acc game.Account, now time.Time) []game.Gift {
	return s.box(acc, now, playerBox)
}

// PickUpGift removes gift id from the box of an account and returns it.
func (s *Store) PickUpGift(acc game.Account, id uint64, now time.Time) (game.Gift, bool) {
	return s.pickUp(acc, id, now, playerBox)
}

// box returns a gift box of an account, expired gifts removed.
func (s *Store) box(acc game.Account, now time.Time, which func(*User) *[]game.Gift) []game.Gift {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.st.Users[acc]
	if !ok {
		return nil
	}
	n := len(*which(u))
	if pruneGifts(u, now); len(*which(u)) != n {
		s.dirty = true
	}
	return slices.Clone(*which(u))
}

// pickUp removes gift id from a gift box of an account and returns it.
func (s *Store) pickUp(acc game.Account, id uint64, now time.Time, which func(*User) *[]game.Gift) (game.Gift, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.st.Users[acc]
	if !ok {
		return game.Gift{}, false
	}
	pruneGifts(u, now)
	b := which(u)
	for i, g := range *b {
		if g.ID == id {
			*b = slices.Delete(*b, i, i+1)
			s.dirty = true
			return g, true
		}
	}
	return game.Gift{}, false
}

// GiftHistory returns the gifts sent and received by an account in the
// last 30 days.
func (s *Store) GiftHistory(acc game.Account, now time.Time) (sent, received []game.GiftLog) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if u, ok := s.st.Users[acc]; ok {
		n := len(u.GiftsSent) + len(u.GiftsRecv)
		pruneGifts(u, now)
		if len(u.GiftsSent)+len(u.GiftsRecv) != n {
			s.dirty = true
		}
		return slices.Clone(u.GiftsSent), slices.Clone(u.GiftsRecv)
	}
	return nil, nil
}

// character returns character id and its user (lock held).
func (s *Store) character(id game.CharacterID) (*User, *Character) {
	u := s.st.Users[s.accounts[id]]
	if u == nil {
		return nil, nil
	}
	for _, c := range u.Characters {
		if c.ID == id {
			return u, c
		}
	}
	return nil, nil
}

// SetCharacterData stores the Hall record of a character of an account.
func (s *Store) SetCharacterData(acc game.Account, id game.CharacterID, data []byte) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, c := s.character(id)
	if u == nil || u.Account != acc {
		return false
	}
	if !slices.Equal(c.Data, data) {
		c.Data = slices.Clone(data)
		s.dirty = true
	}
	return true
}

// SetPatrol records whether the player lends the avatar while away.
func (s *Store) SetPatrol(acc game.Account, id game.CharacterID, lend bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if u, c := s.character(id); u != nil && u.Account == acc && c.NoPatrol == lend {
		c.NoPatrol = !lend
		s.dirty = true
	}
}

// Helpers returns up to n avatars of other accounts that can be lent to the
// player of account acc: its favorites first, then the others in random
// order. Each account lends one avatar.
func (s *Store) Helpers(acc game.Account, n int) []Character {
	s.mu.Lock()
	defer s.mu.Unlock()
	me := s.st.Users[acc]
	var favs, others []Character
	for other, u := range s.st.Users {
		if other == acc {
			continue
		}
		var best *Character
		for _, c := range u.Characters {
			if len(c.Data) == 0 || c.NoPatrol {
				continue
			}
			if best == nil || (me != nil && slices.Contains(me.Favorites, c.ID)) {
				best = c
			}
		}
		if best == nil {
			continue
		}
		if me != nil && slices.Contains(me.Favorites, best.ID) {
			favs = append(favs, *best)
		} else {
			others = append(others, *best)
		}
	}
	mrand.Shuffle(len(favs), func(i, j int) { favs[i], favs[j] = favs[j], favs[i] })
	mrand.Shuffle(len(others), func(i, j int) { others[i], others[j] = others[j], others[i] })
	out := append(favs, others...)
	if len(out) > n {
		out = out[:n]
	}
	return out
}

// Lookup returns a character and the account owning it.
func (s *Store) Lookup(id game.CharacterID) (game.Account, Character, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, c := s.character(id)
	if u == nil {
		return "", Character{}, false
	}
	return u.Account, *c, true
}

// maxPatrolCount bounds each patrol counter.
const maxPatrolCount = 9999

// AddPatrol updates the patrol results of a character.
func (s *Store) AddPatrol(id game.CharacterID, now time.Time, fn func(t *Training)) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, c := s.character(id)
	if c == nil {
		return false
	}
	if c.Patrol.Since == 0 {
		c.Patrol.Since = now.UnixMilli()
	}
	fn(&c.Patrol)
	for _, v := range []*int{&c.Patrol.Battles, &c.Patrol.Wins, &c.Patrol.Quests, &c.Patrol.Successes, &c.Patrol.Thanks} {
		*v = min(max(*v, 0), maxPatrolCount)
	}
	s.dirty = true
	return true
}

// Patrol returns the patrol results of the character in a slot of an account.
func (s *Store) Patrol(acc game.Account, slot int) (Character, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if u, ok := s.st.Users[acc]; ok {
		if c, ok := u.Characters[strconv.Itoa(slot)]; ok {
			return *c, true
		}
	}
	return Character{}, false
}

// ClearPatrol resets the patrol results of the character in a slot.
func (s *Store) ClearPatrol(acc game.Account, slot int, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if u, ok := s.st.Users[acc]; ok {
		if c, ok := u.Characters[strconv.Itoa(slot)]; ok {
			c.Patrol = Training{Since: now.UnixMilli()}
			s.dirty = true
		}
	}
}

// Contact returns the account owning character id when the player of
// account acc knows it: one of its favorites, or a player it exchanged
// gifts with (the game looks them up even when they are offline).
func (s *Store) Contact(acc game.Account, id game.CharacterID) (game.Account, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.st.Users[acc]
	if !ok {
		return "", false
	}
	o, _ := s.character(id)
	if o == nil || !(slices.Contains(u.Favorites, id) || exchangedGifts(u, id)) {
		return "", false
	}
	return o.Account, true
}

// exchangedGifts reports whether character id sent a gift to the user or
// got one from it: a gift waiting in the box, or a line of the history.
func exchangedGifts(u *User, id game.CharacterID) bool {
	for _, g := range u.Gifts {
		if g.From == id {
			return true
		}
	}
	for _, l := range [][]game.GiftLog{u.GiftsSent, u.GiftsRecv} {
		for _, e := range l {
			if e.Character == id {
				return true
			}
		}
	}
	return false
}
