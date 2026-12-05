package store

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base32"
	"slices"
	"sort"
	"strings"
	"time"

	"xvserver/internal/game"
)

// Admin page support: account codes, announcements and system gifts.

// codeEncoding has no padding and no 0/1 (A-Z, 2-7).
var codeEncoding = base32.StdEncoding.WithPadding(base32.NoPadding)

// Code returns the code of an account on the admin page, shown instead of
// its Steam id: "ABCD-EFGH", derived from the Steam id with the server's
// key (it cannot be turned back into the Steam id without the data file).
func (s *Store) Code(acc game.Account) string {
	m := hmac.New(sha256.New, s.key)
	m.Write([]byte(acc))
	c := codeEncoding.EncodeToString(m.Sum(nil)[:5])
	return c[:4] + "-" + c[4:]
}

// AccountByCode finds the account with an admin code.
func (s *Store) AccountByCode(code string) (game.Account, bool) {
	code = strings.ToUpper(strings.TrimSpace(code))
	s.mu.Lock()
	defer s.mu.Unlock()
	for acc := range s.st.Users {
		if s.Code(acc) == code {
			return acc, true
		}
	}
	return "", false
}

// AccountSummary is an account as shown on the admin page.
type AccountSummary struct {
	Code  string   `json:"code"`
	Names []string `json:"names"` // character names, by slot
}

// Accounts lists the accounts with at least one named character.
func (s *Store) Accounts() []AccountSummary {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []AccountSummary
	for acc, u := range s.st.Users {
		var chars []*Character
		for _, c := range u.Characters {
			if c.Name != "" {
				chars = append(chars, c)
			}
		}
		if len(chars) == 0 {
			continue
		}
		slices.SortFunc(chars, func(a, b *Character) int { return a.Slot - b.Slot })
		a := AccountSummary{Code: s.Code(acc)}
		for _, c := range chars {
			a.Names = append(a.Names, c.Name)
		}
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Names[0] < out[j].Names[0] })
	return out
}

// LentAvatar is a character lent to other players ("auto patrol").
type LentAvatar struct {
	Code string
	Character
}

// LentAvatars lists the characters other players can take along while
// their owner is away (the ones Helpers chooses from).
func (s *Store) LentAvatars() []LentAvatar {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []LentAvatar
	for acc, u := range s.st.Users {
		for _, c := range u.Characters {
			if len(c.Data) > 0 && !c.NoPatrol {
				out = append(out, LentAvatar{Code: s.Code(acc), Character: *c})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Notice is an announcement published from the admin page.
type Notice struct {
	ID      uint64 `json:"id"`
	Title   string `json:"title"`
	Message string `json:"message"`
	At      int64  `json:"at"` // publication, Unix seconds
}

// Announcement limits.
const (
	MaxNews        = 20
	MaxNewsTitle   = 64
	MaxNewsMessage = 1000
)

// News returns the announcements, newest first.
func (s *Store) News() []Notice {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := slices.Clone(s.st.News)
	slices.Reverse(out)
	return out
}

// AddNews publishes an announcement. It fails when the list is full.
func (s *Store) AddNews(title, message string, now time.Time) (Notice, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.st.News) >= MaxNews {
		return Notice{}, false
	}
	n := Notice{ID: 1, Title: title, Message: message, At: now.Unix()}
	for _, o := range s.st.News {
		n.ID = max(n.ID, o.ID+1)
	}
	s.st.News = append(s.st.News, n)
	s.dirty = true
	return n, true
}

// DeleteNews removes an announcement.
func (s *Store) DeleteNews(id uint64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.st.News, func(n Notice) bool { return n.ID == id })
	if i < 0 {
		return false
	}
	s.st.News = slices.Delete(s.st.News, i, i+1)
	s.dirty = true
	return true
}

// maxGiftItems bounds the list of known items.
const maxGiftItems = 200

// noteItem remembers an item given by a player (lock held).
func (s *Store) noteItem(item game.Item) {
	if slices.Contains(s.st.GiftItems, item) {
		return
	}
	s.st.GiftItems = append(s.st.GiftItems, item)
	if len(s.st.GiftItems) > maxGiftItems {
		s.st.GiftItems = slices.Delete(s.st.GiftItems, 0, len(s.st.GiftItems)-maxGiftItems)
	}
}

// GiftItems returns the items players gave each other, sorted.
func (s *Store) GiftItems() []game.Item {
	s.mu.Lock()
	out := slices.Clone(s.st.GiftItems)
	s.mu.Unlock()
	slices.SortFunc(out, func(a, b game.Item) int {
		if a.Type != b.Type {
			return int(a.Type) - int(b.Type)
		}
		return int(a.ID) - int(b.ID)
	})
	return out
}

// SendSystemGift puts count items, a gift of the server, in the system box
// of an account (or of every account when acc is ""), skipping full boxes.
// All the copies share one id. It returns the id and the accounts reached.
func (s *Store) SendSystemGift(acc game.Account, item game.Item, count uint8, now time.Time) (uint64, []game.Account) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if count == 0 {
		return 0, nil
	}
	var to []game.Account
	if acc != "" {
		if _, ok := s.st.Users[acc]; !ok {
			return 0, nil
		}
		to = []game.Account{acc}
	} else {
		for a := range s.st.Users {
			to = append(to, a)
		}
	}
	s.st.NextGift++
	g := game.Gift{ID: s.st.NextGift, SentAt: now.UnixMilli(), Item: item, Count: count}
	var reached []game.Account
	for _, a := range to {
		u := s.st.Users[a]
		pruneGifts(u, now)
		if len(u.SystemGifts) >= MaxGifts {
			continue
		}
		u.SystemGifts = append(u.SystemGifts, g)
		reached = append(reached, a)
	}
	s.dirty = true
	return g.ID, reached
}

// SystemGifts returns the system box of an account (expired gifts removed).
func (s *Store) SystemGifts(acc game.Account, now time.Time) []game.Gift {
	return s.box(acc, now, systemBox)
}

// PickUpSystemGift removes gift id from the system box of an account.
func (s *Store) PickUpSystemGift(acc game.Account, id uint64, now time.Time) (game.Gift, bool) {
	return s.pickUp(acc, id, now, systemBox)
}

// SystemGiftBatch is a system gift and the number of boxes it still waits in.
type SystemGiftBatch struct {
	game.Gift
	Waiting int
}

// SystemGiftBatches lists the system gifts not picked up yet, newest first.
func (s *Store) SystemGiftBatches(now time.Time) []SystemGiftBatch {
	s.mu.Lock()
	defer s.mu.Unlock()
	byID := map[uint64]*SystemGiftBatch{}
	for _, u := range s.st.Users {
		pruneGifts(u, now)
		for _, g := range u.SystemGifts {
			if b := byID[g.ID]; b != nil {
				b.Waiting++
			} else {
				byID[g.ID] = &SystemGiftBatch{Gift: g, Waiting: 1}
			}
		}
	}
	out := make([]SystemGiftBatch, 0, len(byID))
	for _, b := range byID {
		out = append(out, *b)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID > out[j].ID })
	return out
}

// CancelSystemGift removes a system gift from every box; it returns the
// number of copies removed.
func (s *Store) CancelSystemGift(id uint64) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, u := range s.st.Users {
		before := len(u.SystemGifts)
		u.SystemGifts = slices.DeleteFunc(u.SystemGifts, func(g game.Gift) bool { return g.ID == id })
		n += before - len(u.SystemGifts)
	}
	if n > 0 {
		s.dirty = true
	}
	return n
}
