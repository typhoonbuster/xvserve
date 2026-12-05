# Dragon Ball Xenoverse (PC) online protocol — interoperability notes

Notes gathered while writing xvserver, for interoperability purposes only.
They describe observable behaviour and data formats; no game code or data is
reproduced. Function addresses refer to the Steam build 1.08.00 of the
executable (image base 0x400000) and are given as landmarks for researchers
who own the game.

## 1. Network configuration

The game's network settings (a JSON configuration among its data files) name
its log-in server. The server and xvredirect rely on the shipped values:

- `loginServer.fqdn`: used in the URL and the `Host` header (which
  `public_host` "auto" hands back for the Hall).
- `loginServer.host`: used for `connect()`; the address is tried with `inet_addr`, then `gethostbyname` (which xvredirect answers).
- `loginServer.port`: 443 (which xvredirect moves to the server's port).
- `loginServer.urlPrefix`: `BirdLoginServer`.
- HTTPS is on, and so is the encryption of the Hall sessions; `isCryptChange` selects AES instead of Twofish for them.
- `IndividualKeyMode` is set: each player has a key of its own, and a Hall connection opens with a HELLO in clear that names its character (section 3). Without it the game would log in at once, with no HELLO.
- `dummyCipherKey`: the key the game falls back on when `enterlobby` gives none; the server always gives one.
- `sendingPacketIntervalMsecToAgentServer`: 200 ms (position updates).

The executable resolves names with `gethostbyname` only (imported from
`ws2_32.dll` by ordinal, no `getaddrinfo`); xvredirect hooks that import and
`connect` (see `xvredirect/xvredirect.c`).

## 2. HTTPS API

Requests:
- form: `METHOD https://<fqdn>/<urlPrefix>/<endpoint>`, `Connection: Close`;
- signature: OAuth 1.0 HMAC-SHA1 in `Authorization` (`0x7132e0`).

Responses:
- HTTP 200 + JSON `{"result":"OK", ...}`, checked at `0x714120`;
- the response headers are matched case-sensitively: `Content-Type`, `Content-Length`, `Transfer-Encoding`, `oauth_token`, `oauth_token_secret` (the server writes these names as they are, where Go would capitalise them, and always sends `Content-Length`).

**TLS** — the embedded axTLS 1.4.9 client is created with `SSL_SERVER_VERIFY_LATER` (`ssl_ctx_new(0x820000, 1)`) and never calls `ssl_verify_cert`, so any certificate is accepted. The certificate must still be parseable by axTLS, which predates SHA-2 signatures:
- SHA-1 signature;
- validity dates encoded as `UTCTime`, so before 2050;
- protocol TLS 1.0/1.1 with RSA key exchange (AES128-SHA, AES256-SHA or RC4).
  The server offers the two AES suites only: the game then uses one of them.

Log-in sequence (state machine at `0x6da530`, state 0xd = ready):

| Step | Request | Expected answer |
|---|---|---|
| 0 | `POST authorize` `{"os":"steam","api_version","region","username":<SteamID, hex>,"ticketBytes"}` | `{uid, storageID}` + headers `oauth_token`/`oauth_token_secret` |
| 2 | `GET getlobbylist` | `{"area":[{aid,numUser,maxUser}]}` — the game picks a lobby itself |
| 4 | `POST update_playrecord` (JSON play record) | `{}` |
| 6 | `GET get_training_result/<slot>` | failure tolerated |
| 7 | `GET clear_training_result/<slot>` | `{}` |
| 8 | `POST updatecharacter/<slot>` (JSON character) | `{}` |
| 9–10 | `getlobbylist`, then `GET enterlobby/<x>/<aid>` | `{token (32 hex), rt_host, rt_port, rt_key, nrt_host, nrt_port, nrt_key, cid}` |
| 11 | `POST get_playrecords {"ids":[cid]}` | **binary**: `u16 len \| u16 n \| n × 213-byte records \| u16 checksum` |
| 12 | `GET get_winner_list` | `{"winners":[{pid,times}]}` (the winners of the finished tournaments; the server has none) |

Play record (213 = `0xd5` bytes, read at `0x6efa10`), sent by
`get_playrecords` and by the Hall's NRT `0xd008` ("game data" of another
player):

| Offset | Type | Field |
|---|---|---|
| 0x00 | u64 | cid |
| 0x08 | u16 ×6 | tpqClear, offlineTMQClear, onlineTMQClear, freeBattle, playerMatch, rankMatch |
| 0x14 | u16 ×6 | 1v1 battle/win/loss, 2v2 battle/win/loss |
| 0x20 | u16 ×13 | 3v3 battle/win/loss, tenkaichiBudokai, noDamageClear, shenlong, ultimateKO, dragonBall, onlineEvent, defeatedEnemy, partyJoining, justGuard, reviving |
| 0x3a | u32 | helpingDuration |
| 0x3e | u8 ×6 | completion rates: extra mission, costume, TPQ, TMQ, craft recipe, total |
| 0x44 | u32 ×17 | teachers (the server keeps the low 29 bits) |
| 0x88 | u8 | currentTeacher (1-based, 0 = none) |
| 0x89 | u8 ×8 | battle style rates: kidan attack, striking attack, kidan tech, striking tech, throwing tech, parry, buff, guard |
| 0x91 | u32 ×16 | tournament records (sign = flag, `0x7fffffff` = none) |
| 0xd1 | u8 ×4 | unknown, sent as 0 |

The order of the u16 counts is the one of the game's in-memory structure,
from which `update_playrecord`'s JSON is built (`0x6deb80`), not the JSON
order.

Lobby choice: with its default settings (LobbyLotType 2, ToleranceRatio 90 %)
the game picks at random among the listed lobbies where
`numUser < round(maxUser × 0.9)` (type 0 = first eligible, type 1 = least
populated). The server lists only the lobby being filled and advertises
`maxUser = capacity + capacity / 9 + 1` so that the game accepts it up to its
real capacity. The `token` returned by `enterlobby` is the one the game sends
in the 0x9001 log-in of both Hall servers, and the `id` of the client HELLO is
the `cid`. The game connects to the Hall servers 2 or 3 seconds after
`enterlobby`, which it calls before every entry: the server accepts a token
for new connections for 5 minutes. `rt_key` and `nrt_key` are a random key
made for that entry (the same for both servers), unless `cipher_key` sets
one key for everybody.

Other endpoints:

| Endpoint | Answer |
|---|---|
| `get_information/<region>/<language>` | `{"information":[{title,informationType,message,begin_at,end_at}]}`: `informationType`, `begin_at` and `end_at` must be JSON numbers (FUN_00714e50 reads them with `atoi`/`_atoi64`), or the whole list is rejected. The dates are Unix times in milliseconds: the answer handler (`0x6e3bc0`) divides them by 1000 and converts them to local time, and only the entries open now are kept (`0x70deb0`). The list is shown by the "Events" button of the Hall's bulletin board (window "Information", `0x668b50`) |
| `get_system_message/<date>` | `{"message":"…","date":n}`: the game sends the `date` of the last message it got and shows the message when the answer has another, non-zero `date` (FUN_006e4070). Not seen in the traces yet; the server answers `date` 0 (nothing shown) |
| `get_event_list` | `{"list":[{event_type,event_id,extra_info,begin_at(ms),end_at(ms)}]}`, all numbers (parser `0x716220`). Asked once the game is logged in to the NRT server (`0x6f1d90`); the game keeps the events open now (`0x6dd5a0`, `0x70deb0`, with its local clock). The server holds no event and answers an empty list |
| `join_event/<type>` | `{"qp":n}`: the entry to a World Tournament. The game sends the **type** of the open event, not its id (`0x6dccd0`, called by `0x70bda0` once the counter has checked the player, `0x61beb0`). Not served: the game only sends it while an event is open |
| `report_qp {winner_cid,winner_delta,loser_cid,loser_delta}` | `{}`: the points of a tournament match. Which of the two games sends it is not known (request built at `0x6dcda0`, sent through the virtual method at `0x6f38c0`). Not served |
| `get_ranking_list` | `{"rankings":[{times,num_ranker,begin_at,end_at}]}`: the tournaments that have a ranking. Asked by the ranking board of the Hall (lobby script `leaderboard`, instruction `0x23`; view `0x6cdee0`), which then looks for one tournament (`times`) in the list and asks its pages. The server answers an empty list |
| `get_ranking/<times-1>/<offset>/<count>` | `{times,begin,"ranking":[{pid(≤19),qp,region(≤4),race}]}`. The server answers an empty page |
| `upload_kpi` | `{}` |
| `send_gift/<n>/<to cid>/<type>/<item>/<count>` | `{}` (gift path outside the Hall) |

Connected without entering the Hall (the "solo" city, log-in path `get_cid`),
the game asks the API for what the Hall servers give otherwise (NRT `0xd1xx`
favourites, `0xf0xx` gifts), as binary answers (`u16 len | data | u16
checksum`). A FavoriteMember is type 8 of the game's deserializer
(`0x70ee30`), a gift item type 0x11 (`0x70f730`, read at `0x6f66a0`):

| Endpoint | data |
|---|---|
| `get_favorite_list` | `u16 n \| FavoriteMember[n]` — the game waits for it before entering the city |
| `append_to_favorite_list` / `remove_from_favorite_list` `{"favorites":[cid]}` | JSON `{}` |
| `get_player_history` | `u16 n \| entry[n]` (empty) |
| `get_item_box_status` | `u8 user gifts \| u8 system gifts` |
| `get_item_box_detail` | `u16 n \| item[n] \| u16 m \| item[m] \| u64 now` |
| `pick_up_user_gift/<id>`, `pick_up_system_gift/<id>` | `item` |
| `get_gift_reception_history`, `get_gift_transmission_history` | `u16 n \| (u64 cid \| u64 time \| u64 gift)[n]` |

Auto patrol ("Remain for Training", see `0x9009`): avatars lent to other
players as AI partners. Binary answers use the framing of `get_playrecords`
(`u16 len | data | u16 checksum`, data = `u16 n | entry[n]`):

| Endpoint | Answer |
|---|---|
| `hire_helpers/<n>/0` | binary, entry = `u64 cid` (battle partners) |
| `hire_casts/<a>/<n>/1` | binary, `u16 n \| u64 cid[n] \| u16 m \| u64 cid[m]` (quest partners) |
| `POST get_character_information {"ids":[...],"part":0}` | binary, entry = `u64 cid \| character record (98 bytes)` |
| `POST get_character_names {"ids":[...]}` | binary, entry = `u64 cid \| char name[16]` |
| `POST get_character_owner_information {"ids":[...]}` | binary, entry = `u64 cid \| char owner[16]` |
| `pickup_characters/<n>` | binary, entry = `u64 cid \| char owner[16] \| record (98 bytes)` |
| `POST report_win_result {"helpers":[cid...],"purpose":n}` | HTTP 200 (body ignored); `purpose` 1 = parallel quest |
| `thank_you_friend/<cid>` | HTTP 200 (body ignored) |
| `get_training_result/<slot>` | `{"bonus":{"time":<start, Unix ms>,"exp","zeny","totalBattleCount","totalWinCount","totalQuestCount","totalSuccessCount","thankYouCount","bonusItems":[{itemType,itemID}]}}` (no `bonus`: nothing to give) |
| `clear_training_result/<slot>` | `{}` |

Seen in game: in the solo city the game asks `pickup_characters/20`
periodically and shows the avatars as yellow-named characters; recruiting
one for a parallel quest sends `hire_casts/0/1/1`, then
`get_character_information` and `get_character_owner_information`, and the
won quest `report_win_result` with `purpose` 1.

`time` is read as a 64-bit integer, `exp`, `zeny` and `thankYouCount` as
32-bit and the counts as 16-bit values (`0x7153a0`), so the server caps the
counts at 65535.

Event types, as tested by the lobby scripts (`IS_EXIST_EVENT_INFO` / `IS_OPENED_EVENT`, `0x5e7b40`):
- 0 = online World Tournament;
- 1 = online event quest (`TMQ_99<id>`, `0x61cf10`);
- 2 = not used by the lobby scripts.

An event in the game's list: begin (+0x00) and end (+0x10) dates, type
(+0x20), `extra_info` (+0x24), id (+0x28).

The World Tournament counter of the Hall runs a lobby script that first
tests `IS_OPENED_EVENT(0)`: without an open event of type 0 it only says
that the tournament is not ready yet. With one, it checks that the player
has unlocked the tournament and is not in a party, then opens the tournament
menu (instruction `0x21`, `0x618d00`), which sends `join_event`.

This server holds no event (see the README, "Online events"): it would need
dates to open and close them, which nothing administers yet.

## 3. Hall TCP sessions

Framing (little-endian; `0x799360` / `0x799550`):

```
u16 L | outer[L]       outer = AES-128-CBC(zero IV, PKCS#7)(inner)   key = rt_key / nrt_key
inner = u16 n | data[n] | u16 ~sum(data bytes taken as signed chars)
```

`rt_key` and `nrt_key` are 32 hex digits (an AES-128 key), the only form the
server accepts. The game sets the key of a connection from the `enterlobby`
answer when it connects (`0x708c70` for RT, `0x6fc7e0` for NRT) and encrypts
every packet with it, except the HELLO.

Handshake (**HELLO**):
- the client sends `"HELLO" | u64 cid` in clear (`L = 0x0d`), without the
  inner header: the game builds this one packet without a key (`0x7088c0`
  for RT, `0x700670` for NRT), so that the server learns whose key encrypts
  the rest;
- the server answers the same 13 bytes in clear, then reads the connection
  with the key of that character: the one of its `enterlobby` of the last 5
  minutes. It answers the HELLO of any character, so that the answer tells
  nothing, and closes the connection when the next packet, the 0x9001
  log-in, does not open with that key;
- a HELLO encrypted like a command is not a packet of the game and closes
  the connection.

A character has one connection to each server: a newer one closes the older
one.

Headers:

| Direction | Layout |
|---|---|
| client → server | `u64 seq \| u16 state \| u16 cmd` |
| server → client (RT) | `u64 ts \| u16 state \| u16 cmd \| u16 extra` |
| server → client (NRT) | same as RT + `u64 arg` |

`extra` is a result code: 0 = success. The NRT `arg` is the receiver's cid
(the sender's for chat messages), and the NRT server always sends `state` 1.

### RT (positions, `0x708b00`)

| cmd | Direction | Body |
|---|---|---|
| 0x9001 | C→S | `u64 cid \| u8 token[16]` |
| 0x9001 | S→C | none; `state` sets the client state |
| 0x0000 | C→S | Entry |
| 0x0000 | S→C | `Entry (receiver) \| u16 n \| Entry[n]` (n ≤ 100; the news of the other avatars, by character id, see below) |

Entry (32 bytes): `u64 cid | u32 x | u32 y | u32 z | u16 pose | u16 equipmentVersion | u8 exParam[8]`.
- the high byte of `y` holds the Hall area;
- `exParam[3]` flags (read at `0x707e50`): 0x01 = present, 0x04 =
  hidden/loading, 0x08 = busy (in a party).

What the game does with the entries of an answer (`0x707e50`):
- an entry is shown, or updates the avatar the game has, if it is present,
  not hidden, and in the same Hall area as the game's own avatar; any other
  entry makes the game remove that avatar at once;
- an avatar the answer has no entry for stays as it is: the game counts the
  answers in a row without it and removes it at the 20th;
- with more than 100 avatars to show from one answer, the game keeps the 100
  closest to its own;
- while its own avatar has the hidden flag, the game drops all the avatars at
  each answer.

So the server does not repeat the whole Hall in every answer. It remembers
what each game shows and sends: the avatars that are new to it; those that
changed, at most `rt_max_moving_avatars` per answer, the ones whose news are
the oldest first; a reminder of each avatar that did not change every 12
answers; and, once, an avatar that went to another area. Avatars that are
hidden, gone, or beyond the 100 closest of the area are simply not sent any
more. A game whose own avatar is hidden, or that is off the floor (state 6),
gets no entry and is sent everything again afterwards.

Server-driven states (`0x707e50`):
- 1→2: the client sends an empty entry;
- 2→3: it sends its real position and enters the Hall;
- 6: the client is off the floor of the Hall, in a room. It forgets the
  other avatars, reports the Hall area 7 with the hidden flags (`0x708d60`),
  sends its entry ten times less often (`0x708f30`) and drops the chat of
  the Hall. On the change to 6 a game in a party asks the NRT server for
  its room (`0x70b870`, then 0xe102). The server sends 6 to the players of a
  quest room, and 3 again once they are out of it.

### NRT (`0x6fbf20`)

| cmd | C→S (after `u64 cid`) | S→C |
|---|---|---|
| 0x9001 | `token[16]` | — |
| 0x9009 | `u8` (log-out; 1 = "Remain for Training", lend the avatar) | `u8` |
| 0x8000 | — (keep-alive) | — |
| 0xd001 | `u64 target \| u16 part` | `u64 target \| u16 part \| data(part)` |
| 0xd002 | `u16 part \| data(part)` (publishes own character) | — |
| 0xd003 | `u16 n \| u64 target[n]` | `u16 n \| (u64 cid \| char name[16])[n]` (CharacterName, type 9) |
| 0xd004 | `u64 target` | `u64 target \| char owner[16]` (owner = account, see below) |
| 0xd008 | `u16 n \| u64 target[n]` | `u16 n \| play record[n]` ("game data" of a player) |
| 0xd009 | `u64 target` | `u64 TargetID` (Hall of the target); `extra` ≠ 0 = not connected |
| 0xd101 / 0xd102 | `u64 target` (add to / remove from the favourites) | `u64 target`; `extra` ≠ 0 = failed |
| 0xd103 | — (favourite list, at log-in) | `u16 n \| FavoriteMember[n]` |
| 0xf001 | `u64 to \| u8 type \| u16 item \| u8 count` (send a gift) | — (`extra` = result) |
| 0xf002 / 0xf003 | — (gifts sent / received) | `u16 n \| (u64 cid \| u64 time \| u64 gift)[n]` |
| 0xf004 | — (gift count, at log-in) | `u8 user gifts \| u8 system gifts` |
| 0xf005 | — (gift box) | `u16 n \| item[n] \| u16 m \| item[m] \| u64 now` |
| 0xf006 / 0xf007 | `u64 gift` (take a user / system gift) | `item` |
| 0xf000 | — | notice pushed by the server: `u64 kind` (handled at `0x6fbb90`). 0xf00f: a gift arrived (sent to the games of the recipient's account). 0xe00f: the character the packet names (the `u64` after the header) invites the player into its party. Kinds the server does not send: 0xe010 (the game asks for its party again), 0xe10f (it asks for its room again), 0xe900 to 0xe93c (the server stops in `kind − 0xe900` minutes) |
| 0xd006, 0xd503, 0xd703 | … | `u16 n \| entries` (lists, read at `0x710330`), answered empty |
| 0xd005, 0xd007, 0xd702, 0xf000 | … | — (acknowledged) |
| 0xb001 (chat) | `u16 type \| u64 to \| u16 len \| text` | same, sender in `arg` |

- **owner** (0xd004): the 16 hex digits the game sent as `username` at log-in
  (its little-endian Steam ID). The game parses it as hex (`0x70df60`) into
  the Steam ID of the player; any other value marks the player as unknown,
  and the "game
  data", favourite, party and gift features then fail (the game reports that
  it could not get the player's information). The game also asks for the
  owner of each favourite when entering the Hall and waits for the answer: a
  refusal there ends the entry with an error saying that the server is
  unavailable.
- **status** (0xd009 then chat): when 0xd009 succeeds for another player, the
  game sends it a chat message `PST` (type 3) and waits for its answer
  `PSR:<state>,<flag>`. A player who is not connected must be reported by
  0xd009 (`extra` ≠ 0, handled at `0x6f6070`), or the "game data" screen
  waits forever. Records of
  players who are not in the Hall (0xd001) come from the saved data.
- **play record** (0xd008): the 0xd5-byte record of `get_playrecords`
  (serializer type 0x14; the answer is read at `0x6f5a90`, which reads the
  first record with `0x6efa10`). Unknown characters are left out; an empty
  list is reported by the game as missing player information.
- **FavoriteMember** (type 8, read at `0x70ee30`): `u64 cid | char name[16] |
  u8 race | u8 level` (race 8 = unknown; level = byte 96 of the character
  record, its spec part ending with rank (95) and level (96); `0x68ed10`
  fills it the same way for the players met in game). After a successful
  0xd101 the game adds the entry itself.

- **gift item** (ReceivedGiftItem, type 0x11, serializer `0x70f730`): `u64 |
  u64 sent (Unix ms) | u64 gift id | u64 sender cid | u8 type | u16 item |
  u8 count`. The game keeps
  the third field as the id it sends back to take the gift, and shows
  720 hours minus the age of the gift (gifts last 30 days). Outside the Hall
  the game sends gifts with `send_gift/<n>/<to>/<type>/<item>/<count>`.
  The gift box (`get_item_box_detail`, 0xf005) holds two lists read with the
  same record (`0x6f64d0`): the gifts of players, then the system gifts
  (gifts of the server). The game only looks the sender up when it is not 0
  (`0x6f66a0`), so system gifts carry sender 0; the remaining time is only
  computed for the first list. Which of 0xf006 / 0xf007 takes system gifts is
  not known: the server looks in both boxes for both (gift ids are unique
  across them).

Character data (serializer at `0x711430`, types 10–15; the parts at
`0x7119e0`..`0x711ce0`):

| Part | Content | Size |
|---|---|---|
| 0 all | parts 1–5 concatenated | 98 bytes |
| 1 basic | `u8 race \| name[16] \| 13 appearance bytes` | 30 bytes |
| 2 equips | `6 × (u16 item \| 4 × u8 colour) \| u8 charm` | 37 bytes |
| 3 skill | `8 × u16` | 16 bytes |
| 4 spec | `u32 exp \| 10 × u8` | 14 bytes |
| 5 subspec | `u8` | 1 byte |

Parties (`0xe0xx`, requests built at `0x6fe240`.., answers handled at
`0x6f7eb0`.., handler table at `0x6fc140`):

| cmd | C→S (after `u64 cid`) | S→C |
|---|---|---|
| 0xe008 | `u8 purpose \| u8 policy \| u8 option \| u8 hideFromOthers` (settings) | — (`extra` = result) |
| 0xe009 | `u8 policy \| u8 option \| u8 hideFromOthers` | — |
| 0xe002 | — (enter a party: the one that invited the player, else its own; the game then reports status 2 in `PSR`) | — |
| 0xe001 | `u64 member` (the leader accepts a join request, or invites a player) | `u64 member`, also on failure; for an invitation, once the player answered |
| 0xe00a | `u64 member` (the leader gives up a member it added, or the player it invited) | — |
| 0xe003 | — (leave, or refuse an invitation; the game resets its party state at once) | — |
| 0xe00b | `u8` (hide) | — |
| 0xe007 | — (party information) | `u8 policy \| u8 option \| u8 hide \| u16 n \| MemberInformation[n]` (type 5: `u64 cid \| char owner[16]`), leader first; on failure `u16 n` only |
| 0xe004 / 0xe005 / 0xe006 | `u8` / — / — | — |

The purpose is the size of the party (2 or 3): the leader's game ignores join
requests once that many members are listed. A player gets into a party in
one of two ways:
- it asks to join: its game sends `PTH` to the leader (private chat message,
  type 3, text `PTH:...`); the leader's game sends `0xe001` with the player,
  2 to 30 seconds later in the recorded sessions (the leader confirms);
- the leader invites it: the leader's game sends it `PST`, its game answers
  by itself `PSR:<party state>,<flag>` (sent at `0x6f6b60`; party state 0 =
  no party, the flag says whether it is in a room), and the leader's game
  sends `0xe001` at once, then waits for the answer (it can give up with
  `0xe00a`, `0x70b7c0`). The server sends the player a notice `0xf000` of
  kind 0xe00f naming the leader: its game asks for the party (`0xe007`,
  answered with the party that invites it) and shows the question
  (`0x6e7bf0`, `0x6e7a90`; it refuses by itself, with `0xe003`, when the
  player is busy or already in a party). Yes: the game asks for the Hall of
  the leader (`0xd009`, sent at `0x700430`), then enters the party with
  `0xe002` (`0x6f6070`, `0x6f0990`); the server adds the player and only
  then answers the leader's `0xe001`. No: the game sends `0xe003`
  (`0x70b570`), and the leader's `0xe001` gets a failure.

The server remembers for 5 minutes the `PTH` and the `PSR:0,...` it relays
and refuses an `0xe001` for a player whose game sent neither to that
leader. It invites one player at a time for a leader, never a player it
knows in a party or already invited, and not again within a minute a
player who refused; an invitation left without answer for a minute ends
(the leader's `0xe001` gets a failure, at the next keep-alive of any game).
For a join request the server
adds the player, sends it an `0xe002`
success (handled at `0x6f8070`: the game enters the party state, asks for
`0xe007` and marks the player as a member on the HUD, `0x626820`; until then
it drops `0xe007` and the party channel), and sends `0xe007` to every
member. The owner of each member is the hex Steam ID of its account, as in
`0xd004` (read at `0x70e080`, `0x70df60`): the games connect to each other
with it (text that is not hex makes a game take the member as connected at
once, without a connection). The leader's game waits until the new member
is listed (`0x6e7e20`), then sends `PTJ` messages on the party channel (chat
type 2, recipient 0, sent at `0x700890`; `0x6f6b60` drops such messages
when not in a party), which the server relays to the members of the
sender's party only, and the games connect to each other; a game not
connected within 30 s stops with a communication error (`0x6e7d40`).
`0xe007` is sent again when a member leaves; a list without the leader
tells the games the party is over.

Starting a quest or a battle (counter of the Hall, `0x619d30`, `0x6fea30`,
`0x700af0`): the leader picks a kind, 0 for a parallel quest, 1 to 3 for the
three online battle modes. It sends `RDY:kind,…` on the party channel, the
members answer `RDY`, and the leader sends `BGN` and `0xe00b` (hide).

- Parallel quest (kind 0): every game sends `0xe109` (no body); its answer
  has no body. On success (`0x6fa090`) a member asks for its room with
  `0xe102`, and the leader only notes that it will host. The leader's game
  goes on once it has also asked for its room, which it only does when the
  RT server changes its state to 6 (section RT): the server therefore puts
  the party in a quest room at the leader's `0xe109` (one team, the leader
  first, joined by no other team) and sends state 6 to its players. Each
  game then gets its room with `0xe102` (`ready` 0, no lobby): the leader,
  first of the team, is the host (`0x6f1bc0`), creates its Steam lobby and
  shares it with `RID:<hex id>` on the party channel (`0x6ff160`; the server
  is not told), and the members join it; the quest runs between the games.
  A game that gives up sends `RMX` on the party channel and, in state 6,
  `0xe103` (`0x700ed0`): it leaves the room and gets state 3 again. A
  member who leaves the party leaves the room too, the room ends with the
  party, and a game that logs in to the Hall again is out of its room (with
  its party when it leads it): it is back on the floor of the Hall.
- Online battle (kinds 1–3): the leader sends `0xe101` with the kind, then
  every game asks for its room with `0xe102`.

Battle rooms (`0xe1xx`, requests built at `0x6febd0`.. by the network
object, vtable `0x15b1448` slots `0xa4`..`0xcc`; answers handled at
`0x6f9340`.., table at `0x6fc140`; after the `u64 cid`):

| cmd | C→S | S→C |
|---|---|---|
| 0xe101 | `u8 kind` (enter, sent by the leader) | — |
| 0xe102 | — | `u8 ready \| u64 lobby \| u16 n \| Member[n] \| u16 m \| Member[m]`; on failure `u16 0 \| u16 0` |
| 0xe103 / 0xe105 | — (leave; `0xe105` from a battle room) | — |
| 0xe104 | — (the battle starts) | — |
| 0xe106 | `u64 lobby` (the Steam lobby the host created) | — |
| 0xe107 | `u8 count \| u8` (search) | `u16 n \| u64[n]` |
| 0xe108 | `u8 \| u16 n \| u64 cid[n]` | — |
| 0xe109 | — (start of a quest) | — |
| 0xe10a | `u8 \| u8 \| u8` (search) | `u16 n \| u64[n] \| u16 m \| u64[m]` |
| 0xe10b | `u8` | — |

Member = `u64 cid | char owner[16]` (hex Steam ID, as in `0xe007`). The
server puts a party (or a player alone) in a room of the same kind (the
oldest waiting one first) against a party of the same size, one team each,
and sends `0xe102` to the players of
a room whenever it changes. The games connect to the players they do not
know yet. The first player of team 0 is the host (`0x6f1bc0`): while the room
has no lobby (`ready` 0) the host creates a Steam lobby and sends its id with
`0xe106`, and the others ask again every 10 s (`0x6e87c0`); once the lobby is
known (`ready` 1) every game joins it and the battle runs between them. A
leader leaving takes its team out; when the host leaves, the lobby is
forgotten and the next host creates another. The use of the two searches is
not known (the answers are posted as an event, `0x6fa120`, `0x6fa300`): the
server answers empty lists. `0xe108` and `0xe10b` have no answer handler in
the game and are acknowledged.

Any unknown command is answered with a failure: the game waits for an answer
and leaves the server after a while otherwise (`0xe1xx` answers read a
`u16` count even on failure).

Searches answer `u16 n | entries` (at most 32, by character id: the order
means nothing to the game):

- `0xd502` (SearchParties) takes `u8 purpose | u8 policy | u8 option`
  (0xff = any); entry (type 7, read at `0x6fab40`) = `u64 leader cid |
  char name[16] | char region[4] | char owner[16] | u8 race | u8 rank |
  u8 level | u8 purpose | u8 members`. The server lists the open parties of
  the Hall that match, are not full or hidden, and are not the player's own.
- `0xd501` (SearchUser) takes 4 filter bytes (0xff = any; built at
  `0x6ffb50` from four menu choices below 4, 10, 3 and 3, `0x6f0fa0`;
  meaning unknown); entry (type 6, read at `0x6fa800`) =
  `u64 cid | char name[16] | char region[4] | u8 status (≤ 2) | u8 | u8 |
  u32 | char owner[16]`. The server lists the other players of the Hall with
  status 0, then race, rank and level (assumed from the party entry), and
  does not apply the filters.
- `0xd503` is answered with an empty list, although the game is not known to
  send it.
