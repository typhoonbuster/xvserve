package api

// Online events: World Tournaments and event quests.
//
// The game learns the online events and their dates from get_event_list
// when it enters the Hall, and keeps those that are open. A World Tournament
// is such an event: its counter in the Hall only takes entries while one is
// open, and otherwise tells the player that it is not ready yet, as between
// two tournaments.
//
// This server holds no event: it announces none, and keeps no entry, points
// or ranking. The game still asks for the list of events when it enters the
// Hall, for the winners of the tournaments when it logs in, and for the
// tournament rankings when a player looks at the ranking board of the Hall:
// the answers say that there are none. (Leaderboards kept by Steam do not
// go through the server.)

// noEvents is the answer of get_event_list.
type noEvents struct {
	List []struct{} `json:"list"`
}

// noRankings is the answer of get_ranking_list: the tournaments that have a
// ranking.
type noRankings struct {
	Rankings []struct{} `json:"rankings"`
}

// emptyRanking is the answer of get_ranking: a page of the ranking of a
// tournament, named by its number ("times").
type emptyRanking struct {
	Times   int        `json:"times"`
	Begin   int        `json:"begin"`
	Ranking []struct{} `json:"ranking"`
}

// noWinners is the answer of get_winner_list: the winners of the finished
// tournaments.
type noWinners struct {
	Winners []struct{} `json:"winners"`
}

func (s *Server) getEventList(c *ctx) (any, error) {
	return noEvents{[]struct{}{}}, nil
}

func (s *Server) getRankingList(c *ctx) (any, error) {
	return noRankings{[]struct{}{}}, nil
}

// getRanking: get_ranking/<index>/<begin>/<count>, a page of the ranking of
// the tournament whose number is index+1.
func (s *Server) getRanking(c *ctx) (any, error) {
	return emptyRanking{c.number("index") + 1, max(c.number("begin"), 0), []struct{}{}}, nil
}

func (s *Server) getWinnerList(c *ctx) (any, error) {
	return noWinners{[]struct{}{}}, nil
}
