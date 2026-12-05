package api

import "strings"

// route is one endpoint of the API.
type route struct {
	name    string   // the endpoint, the first path segment
	params  []string // names of the path segments after it ("_": not used)
	session bool     // needs the session given by authorize
	handle  handler
	about   string
}

type handler func(s *Server, c *ctx) (any, error)

const (
	open        = false // no session needed
	needSession = true
)

// endpoint makes a route from the path the game asks for: the endpoint's
// name, then its arguments as {name}.
func endpoint(path string, session bool, h handler, about string) route {
	parts := strings.Split(path, "/")
	r := route{name: parts[0], session: session, handle: h, about: about}
	for _, p := range parts[1:] {
		r.params = append(r.params, strings.Trim(p, "{}"))
	}
	return r
}

// paramsOf names the path arguments of a request (the missing ones are left
// out).
func (r route) paramsOf(args []string) map[string]string {
	m := map[string]string{}
	for i, name := range r.params {
		if i < len(args) && name != "_" {
			m[name] = args[i]
		}
	}
	return m
}

// routes are the endpoints the game uses, by feature (one file each).
var routes = []route{
	// Log-in (login.go)
	endpoint("authorize", open, (*Server).authorize, "log-in with a Steam ticket: the session and the account number"),
	endpoint("request_logout", open, (*Server).nothing, "log-out: nothing to do"),
	endpoint("get_cid/{slot}", needSession, (*Server).getCID, "character id of a save slot (solo city)"),
	endpoint("upload_kpi", needSession, (*Server).nothing, "play statistics: ignored"),

	// Halls (halls.go)
	endpoint("getlobbylist", needSession, (*Server).getLobbyList, "the Hall to join: the one being filled"),
	endpoint("enterlobby/{_}/{hall}", needSession, (*Server).enterLobby, "a place in a Hall and the address of the Hall servers"),

	// Characters (characters.go)
	endpoint("updatecharacter/{slot}", needSession, (*Server).updateCharacter, "name and race of a save slot"),
	endpoint("get_character_names", needSession, (*Server).getCharacterNames, "names of characters"),
	endpoint("get_character_information", needSession, (*Server).getCharacterInformation, "Hall records of characters"),
	endpoint("get_character_owner_information", needSession, (*Server).getCharacterOwnerInformation, "accounts of characters the player knows"),

	// Play records (playrecords.go)
	endpoint("update_playrecord", needSession, (*Server).updatePlayRecord, "the account's play record"),
	endpoint("get_playrecords", needSession, (*Server).getPlayRecords, "play records of characters"),

	// Online events (events.go): the server holds none
	endpoint("get_event_list", needSession, (*Server).getEventList, "online events and their dates: none"),
	endpoint("get_ranking_list", needSession, (*Server).getRankingList, "tournaments that have a ranking: none"),
	endpoint("get_ranking/{index}/{begin}/{count}", needSession, (*Server).getRanking, "one page of a tournament ranking: empty"),
	endpoint("get_winner_list", needSession, (*Server).getWinnerList, "winners of the finished tournaments: none"),

	// Auto patrol (patrol.go)
	endpoint("hire_helpers/{count}/{_}", needSession, (*Server).hireHelpers, "lent avatars as battle partners"),
	endpoint("hire_casts/{_}/{count}/{_}", needSession, (*Server).hireCasts, "lent avatars as quest partners"),
	endpoint("pickup_characters/{count}", needSession, (*Server).pickupCharacters, "lent avatars with their records (solo city)"),
	endpoint("report_win_result", needSession, (*Server).reportWinResult, "battles won and quests cleared with partners"),
	endpoint("thank_you_friend/{partner}", needSession, (*Server).thankYouFriend, "a partner thanked"),
	endpoint("get_training_result/{slot}", needSession, (*Server).getTrainingResult, "rewards earned by the player's lent avatar"),
	endpoint("clear_training_result/{slot}", needSession, (*Server).clearTrainingResult, "rewards collected"),

	// Favorites and players met (favorites.go)
	endpoint("get_favorite_list", needSession, (*Server).getFavoriteList, "favorite players"),
	endpoint("append_to_favorite_list", needSession, (*Server).appendToFavoriteList, "a favorite added"),
	endpoint("remove_from_favorite_list", needSession, (*Server).removeFromFavoriteList, "a favorite removed"),
	endpoint("get_player_history", needSession, (*Server).getPlayerHistory, "players met: not kept, always empty"),
	endpoint("update_player_history", needSession, (*Server).nothing, "players met: not kept"),

	// Gifts (gifts.go)
	endpoint("send_gift/{_}/{to}/{type}/{item}/{count}", needSession, (*Server).sendGift, "a gift sent from outside the Hall"),
	endpoint("get_item_box_status", needSession, (*Server).getItemBoxStatus, "number of gifts waiting"),
	endpoint("get_item_box_detail", needSession, (*Server).getItemBoxDetail, "gifts waiting: players' and the server's"),
	endpoint("pick_up_user_gift/{gift}", needSession, (*Server).pickUpUserGift, "a player's gift taken"),
	endpoint("pick_up_system_gift/{gift}", needSession, (*Server).pickUpSystemGift, "a gift of the server taken"),
	endpoint("get_gift_reception_history", needSession, (*Server).getGiftReceptionHistory, "gifts received in the last 30 days"),
	endpoint("get_gift_transmission_history", needSession, (*Server).getGiftTransmissionHistory, "gifts sent in the last 30 days"),

	// News (news.go)
	endpoint("get_information/{region}/{language}", needSession, (*Server).getInformation, "announcements and news"),
	endpoint("get_system_message/{date}", needSession, (*Server).getSystemMessage, "the system message: none"),
}

// routeByName indexes routes by endpoint name.
var routeByName = func() map[string]route {
	m := make(map[string]route, len(routes))
	for _, r := range routes {
		m[r.name] = r
	}
	return m
}()

// findRoute finds the endpoint of a request path: the first path segment
// that names one. The segments after it are its arguments.
func findRoute(path string) (route, []string, bool) {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	for i, p := range parts {
		if rt, ok := routeByName[p]; ok {
			return rt, parts[i+1:], true
		}
	}
	return route{}, nil, false
}
