package api

import (
	"log"
	"time"

	"xvserver/internal/store"
)

// News.
//
// get_information gives the announcements published from the admin page
// (newest first), then the news of the configuration open now; the Hall's
// bulletin board shows them. get_system_message would give a message shown
// at once; the server has none.

// Information is a news entry of the configuration ("news" in xvserver.json);
// get_information sends it as a newsEntry.
type Information struct {
	Title   string `json:"title"`
	Type    int    `json:"informationType"`
	Message string `json:"message"`
	BeginAt string `json:"begin_at"`
	EndAt   string `json:"end_at"`
}

type informationList struct {
	Information []newsEntry `json:"information"`
}

// newsEntry is a news entry as the game reads it: begin_at and end_at must
// be JSON numbers, or the game rejects the whole list. They are Unix times
// in milliseconds, and the game only shows the entries open at its local
// time.
type newsEntry struct {
	Title   string `json:"title"`
	Type    int    `json:"informationType"`
	Message string `json:"message"`
	BeginAt int64  `json:"begin_at"`
	EndAt   int64  `json:"end_at"`
}

// newsEnd is the end date of the announcements of the admin page (they stay
// until deleted).
var newsEnd = time.Date(2099, 12, 31, 23, 59, 59, 0, time.UTC)

// newsAt returns the news shown at time now: the announcements of the admin
// page (published at their time, never ending), then the news of the
// configuration open now (by default from yesterday, never ending).
func newsAt(now time.Time, notices []store.Notice, config []Information) []newsEntry {
	info := []newsEntry{}
	for _, n := range notices {
		published := time.Unix(n.At, 0)
		info = append(info, newsEntry{Title: n.Title, Message: n.Message, BeginAt: published.UnixMilli(), EndAt: newsEnd.UnixMilli()})
	}
	for _, n := range config {
		b, e := parseTime(n.BeginAt, now.Add(-24*time.Hour)), parseTime(n.EndAt, newsEnd)
		if !now.Before(b) && now.Before(e) {
			info = append(info, newsEntry{Title: n.Title, Type: n.Type, Message: n.Message, BeginAt: b.UnixMilli(), EndAt: e.UnixMilli()})
		}
	}
	return info
}

// getInformation: the announcements, newest first, then the news open now.
func (s *Server) getInformation(c *ctx) (any, error) {
	return informationList{newsAt(s.now(), s.store.News(), s.cfg.Info)}, nil
}

// systemMessage is the answer of get_system_message/<date>: the game shows
// the message when its date is not 0 and differs from the date it sent.
type systemMessage struct {
	Message string `json:"message"`
	Date    int    `json:"date"`
}

// getSystemMessage: the server has no system message (date 0: nothing is
// shown).
func (s *Server) getSystemMessage(c *ctx) (any, error) {
	return systemMessage{}, nil
}

// parseTime reads a date of the configuration (local time unless it says
// otherwise); def when empty or invalid.
func parseTime(s string, def time.Time) time.Time {
	if s == "" {
		return def
	}
	for _, layout := range []string{time.RFC3339, "2006-01-02 15:04:05", "2006-01-02T15:04", "2006-01-02"} {
		if t, err := time.ParseInLocation(layout, s, time.Local); err == nil {
			return t
		}
	}
	log.Printf("[api] invalid news date %q", s)
	return def
}
