# xvserver

A server that brings back the **online Hall (multiplayer lobby)** of the PC
version of Dragon Ball Xenoverse (Steam, version 1.08) after the shutdown of
the official servers.

> **Disclaimer** — This is an unofficial, non-commercial fan project. It is not
> affiliated with, endorsed or sponsored by Bandai Namco Entertainment or any
> other right holder. "Dragon Ball" and "Dragon Ball Xenoverse" are trademarks
> of their respective owners. This repository contains **no game code, data,
> assets or credentials**: it is an independent implementation of the network
> protocol, written for interoperability. You need your own legitimate copy of
> the game.

## How it works

- **Game side, only the server address and port change, and no game file
  is modified.** xvredirect, a small DLL placed in the game folder, sends the
  game to your server. It is built with the server and handed to the players
  apart: the server itself never touches the game.
- **Server side**, `xvserver serve` implements the HTTPS API used to log in
  and the two TCP servers of the online Hall (positions, avatars, chat,
  parties, battle matchmaking).
- Quests and battles themselves are peer-to-peer through Steam lobbies: the
  server only brings the players together (parties, battle rooms) and never
  handles or modifies the matches.
- A single binary for Windows and Linux.

## Features

### Restored by this server

What the game needs its own server for, and gets back with this one:

- **Connection**: the game logs in with its Steam ticket and is "online", in
  the multiplayer Hall and in the solo city.
- **Multiplayer Hall**:
  - a Hall shared with other players (several Halls, filled one after the
    other) and their avatars: movements, poses, outfits and names;
  - player information: the character of another player (appearance,
    equipment, skills, level) and its play record ("game data"), also when
    that player is not connected;
  - the chat: to the whole Hall, to one's party or to one player;
  - the player search and the party search;
  - battle challenges between players of the Hall.
- **Parties**: creating a party and choosing its settings, asking to join
  one, inviting a player (who is asked first), the member list, leaving,
  removing a member, the party channel and the ready checks before a quest
  or a battle.
- **Quests and battles of a party**, started at the counters of the Hall:
  - a parallel quest: the party gathers in a room and its leader hosts;
  - an online battle, in its three modes: the server puts two teams of the
    same size in a room and gives the others the host's Steam lobby.

  The quest or the battle itself then runs between the games, through Steam.
- **Favourites**: adding and removing a favourite player, the list of
  favourites with their characters, and whether they are connected.
- **Gifts**: sending an item to another player, its notification, the gift
  box, taking a gift, and the lists of the gifts sent and received (kept 30
  days); gifts from the server itself, sent from the administration page.
- **Auto patrol**: leaving one's avatar "for training" when leaving the
  Hall; the avatars of other players as partners in battles and parallel
  quests, and in the solo city; "thank you"s; what the avatar did and its
  rewards at its owner's next log-in.
- **News**: the announcements of the Hall's bulletin board ("Events"
  button).

The "Status" section says which of these were checked with the real game.

### Working without this server

These never went through the game's own server: they only rely on Steam, and
work with or without this server.

- **Online parallel quests** from the quest counter: creating, finding and
  joining a room (a Steam lobby), and the quest itself.
- **Online battles** from the battle counter: the same, with Steam lobbies,
  and the battle itself.
- The **leaderboards**, kept by Steam.

### Not provided

- The online **World Tournament** and the **online event quests**, with the
  rankings and the winners of the tournaments (see "Online events").
- The list of the **players met**: the server keeps none, and the game gets
  an empty list.
- The filters of the player search: a search lists the players of the Hall
  (32 at most) whatever they are. The party search does apply its filters.
- A message of the server shown at once to every player: the game asks for
  one, and the server has none (the announcements do that job).

## Quick start

### 1. Download or build

Each [release](../../releases) holds the server and xvredirect, built:

- `xvserver-linux-amd64.tar.gz`, `xvserver-windows-amd64.zip`: the server
  and its launcher;
- `xvredirect.zip`: xvredirect for the players, `dinput8.dll` and its
  settings `xvredirect.ini`, set to a server on `127.0.0.1`: write the
  address of yours in that file before you hand it out.

Or build them from the sources:

```bash
./scripts/build.sh -host 203.0.113.10
```

This writes to `dist/`:

- `dist/linux`, `dist/windows`: the server and its launcher;
- `dist/client`: xvredirect for the players, `dinput8.dll` and its settings
  `xvredirect.ini`, which holds the server address given by `-host` (default
  `127.0.0.1`) and its port, `-port` (default 32346, the server's
  `https_port`).

It needs Go, and clang, lld and llvm-dlltool for the DLL (no Windows SDK).
The server alone: `go build -o xvserver ./cmd/xvserver`.

### 2. Run the server

```bash
./xvserver serve
```

On first start `xvserver.json` (configuration), a self-signed certificate
(`xvserver-cert.pem` / `xvserver-key.pem`) and the hash of the
administration password (`xvserver-admin.hash`) are created next to it.
Keep these files, `xvserver-data.json` and its `.bak` copy to yourself.

Ports (TCP): **32346** (HTTPS API), **32348** (Hall, real-time), **32349**
(Hall, non real-time), and **32350** for the administration page (see
below). None of them needs administrator rights.

### 3. Give xvredirect to every player

Each player copies `dinput8.dll` and `xvredirect.ini` (from `xvredirect.zip`
or `dist/client`) into the game folder (`DB Xenoverse`, next to
`DBXV.exe`). Deleting both files brings the game back to the official
server; verifying the game files in Steam leaves them in place.

`host` in `xvredirect.ini` (a text file, players can edit it) is the address
of the server: its IP address or DNS name.

The game loads `dinput8.dll` at start, like the DLL-based mods of other
games (its DirectInput calls are passed on to the system's `dinput8.dll`).
Once the game runs (the Steam DRM of the executable checks it in memory at
start, so nothing changes before), when the game looks up the name of its
original server, xvredirect answers with your server's address, and it moves
that connection from port 443 to your server's port. Nothing else changes:
the game's code and files are not modified, the other connections (Steam,
peer-to-peer) are left alone, and HTTPS and encryption stay as they are. The
DLL recognises the game's server name by a hash, so the name itself is not
part of this repository.

- **Linux (Steam Play / Proton)**: Proton loads it by itself, since a DLL
  in the game folder comes before Wine's own. If it does not (with
  `debug=1`, no `xvredirect.log` appears), set the game's launch options in
  Steam (DB Xenoverse > Properties > General) to
  `WINEDLLOVERRIDES="dinput8=n,b" %command%`.
- **Windows**: nothing else to do. Some antivirus programs distrust unknown
  DLLs.
- **ASI loader**: if the game folder already holds a `dinput8.dll` (an ASI
  loader for other mods), keep it and copy xvredirect as `xvredirect.asi`
  instead.
- **Troubleshooting**: `debug=1` in `xvredirect.ini` makes xvredirect write
  `xvredirect.log` in the game folder (whether it is loaded, the redirected
  look-ups and connections; no player data).

### 4. Play

Start the game, pick your character, then choose the **multiplayer Hall**.
Players connected to the same server see each other in the Hall (movements,
poses, outfits, names, chat).

## Docker

The server is also published as a container image,
`ghcr.io/typhoonbuster/xvserve` (Linux, x86-64; the server program alone).
`:latest` is rebuilt at each change of the `master` branch, and each release
is also published under its name (`:v1`), to stay on one version. It
replaces steps 1 and 2 for the server; players still need xvredirect
(step 3).

With Docker and its Compose plugin, put this
[`docker-compose.yml`](docker-compose.yml) in a folder of the server
machine:

```yaml
services:
  xvserver:
    image: ghcr.io/typhoonbuster/xvserve:latest
    restart: unless-stopped
    ports:
      - "32346:32346" # HTTPS API
      - "32348:32348" # Hall, real-time
      - "32349:32349" # Hall, non real-time
      - "32350:32350" # administration page ("127.0.0.1:32350:32350": this machine only)
    volumes:
      - ./data:/data
```

and run, from that folder:

```bash
docker compose up -d
```

Docker then keeps the server running, and starts it again with the machine.

- `docker compose logs` shows the console of the server. The administration
  password of the first start stays readable there: replace it with
  `docker compose exec xvserver /xvserver admin-password`, which shows the
  new one to you alone.
- To update: `docker compose pull`, then `docker compose up -d`.
- To build the image yourself: `docker build -t xvserver .`

### Configuration with the image

The server in the container reads the same `xvserver.json` as anywhere else,
with the same settings (see "Configuration" below). It keeps all its files
in `/data`, which `docker-compose.yml` maps to the `data` folder next to it:
at first start the server creates `data/xvserver.json` there, with the
default settings, next to its certificates and its saved state. Change
`data/xvserver.json`, then `docker compose restart`.

What a container changes:

- **Ports.** The server listens inside the container on the ports of
  `xvserver.json`, and each line of `ports` opens one of them on the
  machine (`"port of the machine:port in the container"`).
  - `rt_port` and `nrt_port`: the server gives these two numbers to the
    games, so the machine must use the same ones. To change one, change it
    in `xvserver.json` and on both sides of its line in
    `docker-compose.yml`.
  - `https_port` and `admin_port`: the port of the machine can be another
    one, by changing the left-hand number alone (`"8443:32346"`). Players
    set the port of the machine as `port` in `xvredirect.ini`.
- **Listening addresses.** Leave `listen` and `admin_listen` empty: inside a
  container `127.0.0.1` is the container itself, and nothing outside it
  reaches a server that listens there. To keep the administration page to
  the server machine, publish its port as `"127.0.0.1:32350:32350"`
  instead. On Linux, a port published by Docker is not filtered by
  firewalls such as ufw.
- **Addresses of the clients.** Some installations of Docker hide them from
  the container (Docker Desktop on Windows and macOS, rootless Docker): the
  server then sees every player, and every visitor of the administration
  page, at one same address. There, raise `max_connections_per_ip` above
  the number of players, and choose who reaches the administration page
  with its published port, not with `admin_allowed_ips`. On Linux,
  `network_mode: host` in place of `ports` gives the container the network
  of the machine itself: the ports and addresses are then those of
  `xvserver.json`, as without Docker.
- **Files.** Keep the names of the files as they are (`cert_file`,
  `data_file`, `log_dir`...): they are in `/data`, the only folder that is
  kept when the container is replaced.

## Administration page (xvserv-admin)

`xvserver serve` also serves an administration page at
`https://<address of the server>:32350/` (<https://127.0.0.1:32350/> on the
server machine). At first start the server prints its password in the
console, once (only a hash of it is kept, in `xvserver-admin.hash`);
`./xvserver admin-password` makes a new one and closes the open admin
sessions. A session ends after 30 minutes without the page open, after 12
hours at most, and at the log-out.

By default any address can reach the page, behind its password. Players
never need its port: keep it closed in the firewall, or say who may reach
the page with `admin_allowed_ips`, a list of IP addresses and networks:

```json
"admin_allowed_ips": ["127.0.0.1", "192.168.1.0/24", "203.0.113.50"]
```

Only the clients of these addresses then reach the page: any other is turned
away as soon as it connects. `"0.0.0.0"` (default) stands for every address.
The server machine itself is only allowed if the list has `127.0.0.1`. The
server judges a client by the address it connects from: behind a reverse
proxy, or in a container whose network hides the addresses of the clients,
that is the address of the proxy or of the container's gateway, for every
client.

The page is served over HTTPS with a certificate of its own
(`admin_cert_file` / `admin_key_file`), created self-signed at first start:
the browser warns once, and the server prints the SHA-256 fingerprint of the
certificate at each start, to compare with the one the browser shows before
accepting it. A certificate from an authority can be put in the same two
files instead. With `"admin_listen": "127.0.0.1"` the page listens on the
server machine alone, and is served there over plain HTTP
(<http://127.0.0.1:32350/>); to use it from another machine, go through an
SSH tunnel (`ssh -L 32350:127.0.0.1:32350 server`).

The page shows:

- the **Halls**: players connected (character name and account code),
  parties and battle rooms;
- the avatars lent for the **auto patrol**, with what they did since their
  owner last collected the rewards;
- the **announcements**: the news the game shows on the bulletin board of
  the Hall ("Events" button). The ones published from the page come first
  and stay until deleted; the ones of `xvserver.json` (`news`) are listed as
  read-only;
- the **system gifts**: gifts from the server to every account or to one
  account. They wait in the second list of the in-game gift box for 30 days
  and can be withdrawn until picked up. The item is given by numbers (type,
  item, count): the page lists the items players already gave each other,
  which the game is known to accept.

Players are never shown by their Steam id: each account has a code such as
`EJ6H-BHL2`, made up from the Steam id with a random key of the server.

## Network

1. TCP ports 32346, 32348 and 32349 of the server must be reachable by the
   players: allow them in its firewall, and forward them to it if it sits
   behind an address translation.
2. Players set the IP address or DNS name of the server as `host` in
   `xvredirect.ini` (or build with `-host` set to it).

With `"public_host": "auto"` (default) every game receives, for the Hall
servers, the name it used to reach the API, which its xvredirect answers with
the address of its own `xvredirect.ini`: there is nothing else to configure.

## Configuration (`xvserver.json`)

| Key | Default | Purpose |
|---|---|---|
| `https_port` | 32346 | HTTPS API port, the `port` of `xvredirect.ini` |
| `rt_port` / `nrt_port` | 32348 / 32349 | Hall servers |
| `listen` | `""` | address the server listens on (empty = all interfaces) |
| `cert_file` / `key_file` | `xvserver-cert.pem` / `xvserver-key.pem` | certificate of the API (self-signed, created at first start) |
| `public_host` | `auto` | address given to the games for the Hall servers |
| `cipher_key` | `""` | debugging: one AES-128 key (32 hex digits) for every Hall session, to read captures. Empty (default): each player gets a random key of its own each time it enters a Hall |
| `lobbies` | 5 Halls of 50 players | Halls, filled one after the other in this order (see below) |
| `news` | welcome message | news shown in game (bulletin board of the Hall, "Events") |
| `rt_push_interval_ms` | 0 | server-side push of Hall positions: the shortest time, in milliseconds, between two unasked answers to a game (0 = off, see "Halls") |
| `rt_max_moving_avatars` | 25 | moving avatars one answer of the positions server carries at most (0 = no limit, see "Halls") |
| `require_steam_ticket` | true | only accept players whose Steam ticket proves they own the game |
| `max_connections_per_ip` | 32 | connections per address on each Hall server (one per game; players behind the same address translation share an address, and so do all the addresses of one IPv6 /64 network) |
| `data_file` | `xvserver-data.json` | saved state (see "Stored data" below) |
| `log_dir` | `logs` | directory of the troubleshooting logs written with `debug` / `trace_packets` |
| `debug` | false | troubleshooting: log each player's log-ins, Hall entries and requests (console and `http.jsonl`, with request bodies; Steam tickets and Steam ids are redacted) |
| `trace_packets` | false | troubleshooting: dump every Hall packet, chat included, to `rt.log` / `nrt.log` (large files) |
| `patrol_rewards` | see below | rewards of an avatar lent to other players ("auto patrol") |
| `admin_port` | 32350 | administration page (0 = off) |
| `admin_listen` | `""` | address the administration page listens on (empty = all interfaces), over HTTPS; `127.0.0.1` = this machine alone, over plain HTTP |
| `admin_allowed_ips` | `["0.0.0.0"]` | IP addresses and networks (`192.168.1.0/24`) whose clients may reach the administration page; `0.0.0.0` = every address |
| `admin_password_file` | `xvserver-admin.hash` | hash of the administration password |
| `admin_cert_file` / `admin_key_file` | `xvserver-admin-cert.pem` / `xvserver-admin-key.pem` | certificate of the administration page when it is served over HTTPS (self-signed, created when needed) |

### Auto patrol

When leaving the Hall, a player may let their avatar "remain for training":
other players then get it as an AI partner in battles and quests. Next time
its owner logs in, the game shows what the avatar did (matches, wins,
quests, "thank you"s) and gives the rewards. The official amounts are not
known; they are set with `patrol_rewards` (each value 0..1000000):

```json
"patrol_rewards": {
  "exp_per_match": 500, "zeny_per_match": 300,
  "exp_per_win": 500, "zeny_per_win": 300,
  "zeny_per_thanks": 100
}
```

In game, these avatars appear in the solo city (connected to the server
without entering the online Hall) as characters with a yellow name: talk to
one and pay zeni to take it along in the next parallel quest.

A match counts when a player is given the avatar as a partner (once a
minute at most for the same player and avatar); a win (or a cleared quest)
and a "thank you" only count once per partner and per match, and only from
the player who was given it.

### Halls

The game chooses its Hall by itself among the Halls the server lists. The
server only lists the first Hall of `lobbies` that still has room, so players
gather in Hall 1 until it is full, then Hall 2 opens, and so on; when a place
frees up in an earlier Hall it is filled first again. A place is reserved as
soon as a game enters a Hall, so players arriving at the same time cannot
overfill it.

Five times per second each game sends the position of its avatar and gets an
answer about the others. A game keeps the avatars it was given, so the answer
only carries news: the avatars of its area of the Hall that moved, at most
`rt_max_moving_avatars` of them (25), plus now and then a reminder of those
that stand still, without which the game would remove them. When more avatars
move at once than an answer carries, they take turns, the ones that waited
the longest first: each one is updated less often, none disappears.

The upload bandwidth of the server, measured with simulated players:

| Full Hall of | nobody moves | one player in five moves | everybody moves |
|---|---|---|---|
| 50 players | 0.4 Mbit/s | 1.0 Mbit/s | 1.7 Mbit/s |
| 100 players | 1.3 Mbit/s | 3.6 Mbit/s | 3.5 Mbit/s |

A player receives about 40 kbit/s at most. With `rt_push_interval_ms` above 0 the
server also sends a game its news as soon as another player moves, without
waiting for its next position, at most once per interval: 100 gives up to ten
answers per second, removes up to 200 ms of lag on the avatars of the others,
and takes about a third more bandwidth.

### Online events

The server holds no online event: no online World Tournament and no event
quest. In the game a World Tournament is an event with opening dates, and
its counter in the Hall only takes entries while one is open: on this server
it answers that the tournament is not ready yet, as it did between two
tournaments. The server keeps no tournament entry, points or ranking, and
tells the game that there are none. Leaderboards kept by Steam do not go
through this server.

## Security and privacy

- **Log-in**: with `require_steam_ticket` (default) the Steam session ticket
  sent by the game is checked offline with Steam's public key: it must be
  signed by Steam, be for this game and belong to the account the game
  claims. No Steam Web API key is needed. The server never stores or logs
  the ticket.
- **Hall servers**: a connection must log in within 10 seconds with the
  Hall token handed out by the API to that character (renewed each time it
  enters a Hall, and good for new connections for 5 minutes), or it is
  closed. Each player gets a key of its own with its token, so no player
  can read or forge the Hall packets of another. A character takes one
  place in its Hall however many connections it opens: the newest replaces
  the others. Connections that have not logged in share a small part of the
  places, and the oldest gives its place when they are taken, so silent
  connections cannot keep the players out. Packet size and rate, chat size
  and rate, and the number of connections (per address and in total) are
  limited; a client that cannot keep up is disconnected instead of slowing
  down the others.
- **Players and their accounts**: players only see and hear the players of
  their own Hall, and only receive the Steam account id of the players of
  their Hall, of their favourites, of the players they exchanged gifts with
  and of the avatars lent to them (the game needs it for the player
  information, favourites, parties and gifts; it is also visible in Steam
  lobbies). A favourite can only be made of a character the server
  presented to the player (a player of its Hall, a lent avatar) or of a
  player it exchanged gifts with: nobody gets the account of a stranger from
  a character id. A leader can only add to its party a player who asked to
  join it; a player it invites is asked, and joins only if it accepts (one
  invitation at a time, never for a player already in a party, and not
  again right after a refusal). Only the host of a battle room gives its
  Steam lobby.
- **Administration page**: reachable by the addresses of
  `admin_allowed_ips` only (every address by default; a client of any other
  is turned away when it connects), random password (only its hash is
  kept), sessions whose token the page keeps for its tab and sends in a
  header (no cookie: a browser sends cookies to every port of a machine),
  closed after 30 minutes without use and 12 hours at most, changes only
  through JSON requests from the page itself, at most 5 log-in attempts per
  minute and per address, checked one at a time. It is
  served over HTTPS with a certificate of its own, not the one of the game
  API; when it listens on this machine alone, over plain HTTP, requests
  naming another host are refused (no DNS rebinding). It never shows Steam
  ids, addresses or chat messages.
- **API**: every request except the log-in needs a session; log-ins are
  limited to 20 per minute per address, and a session to about 20 requests
  per second; request bodies are limited to 64 KiB and connections are
  limited per address and in total; names, races and play records are kept
  within what the game can show.
- **Limits per address**: an IPv4 address, or a whole IPv6 /64 network (one
  machine owns one), counts as one address.
- **What the game itself imposes** (the server cannot change it): the game
  accepts any certificate and only speaks TLS 1.0/1.1 with RSA key
  exchange, so someone on the network path between a player and the server
  could read or change everything, and the key file (`xvserver-key.pem`)
  must stay secret: with it, exchanges recorded earlier can be read. A
  Steam ticket proves who logs in but is not tied to this server: whoever
  gets hold of a player's ticket can log in as that player until it
  expires (a few weeks). A new log-in replaces the session of the real
  player, whose game then loses its connection.
- **Stored data** (`xvserver-data.json`, mode 0600), kept to the minimum the
  game needs, for each Steam account:
  - its Steam id: the account's identity, and what other games need to show
    an offline favourite or a lent avatar;
  - the number the game uses for its save (`storageID`);
  - per character: id, name, race and the last record published in the Hall
    (appearance, equipment, skills, level), shown to other players (player
    information, favourites, auto patrol);
  - the play record (game statistics shown in the player information);
  - favourite players (character ids);
  - gifts waiting in the box and the gift history (item, other character,
    time), both kept 30 days only;
  - system gifts waiting in the box (kept 30 days);
  - for a lent avatar ("auto patrol"), the time it started and its counters,
    until its owner collects them.

  and, for the server itself: the announcements published from the
  administration page, the item numbers players gave each other (not linked
  to anyone) and the random key the account codes of the administration page
  are made from.

  Nothing else: no IP address, region, Steam ticket, token, chat message or
  log of connections is written anywhere. Fields no longer needed are dropped
  from an older data file at the next start. `xvserver-data.json.bak` is the
  file as it was at the last start (one copy to go back to, same contents,
  same mode). If the file cannot be written (disk full...), the server says
  so once, keeps the changes in memory and saves them when it works again.

  In memory only, for as long as a session lasts: the characters the server
  presented to the player (ids), to know who can become its favourite.
- **Logs**: by default the server only logs its own start, stop, warnings
  and errors (refused log-ins and unsupported requests, without any player
  id), and the actions of the administration page (announcement published,
  gift sent to n accounts). What anyone on the network can cause is logged
  a few lines a minute at most, an unknown request once, its path quoted.
  `debug` and `trace_packets` record what each player does, and the chat
  with `trace_packets` (never the Hall tokens): they are meant for
  troubleshooting only (the server warns at start while they are on).
  Addresses are only kept in memory for the limits, and forgotten after a
  minute or with their connection.

## Netcode improvements (server side only)

- **Positions as news**: an answer of the positions server only carries the
  avatars that changed, and reminds the others before the game removes them
  (see "Halls"): a full Hall of 100 players takes 1.3 to 4 Mbit/s of upload
  instead of 26.
- **Position push** (off by default, `rt_push_interval_ms`): the game sends
  its position every 200 ms and only receives the other players' positions
  in the answer. With the push, the server forwards new positions to the
  other players as soon as they arrive, which removes up to ~200 ms of lag on
  remote avatars.
- No Nagle delay on the TCP sessions.
- Above 100 players in an area of a Hall, a game gets the closest ones.

## Status

Verified with the real game (Linux, Proton):

- xvredirect: the game loads it by itself; log-in over HTTPS (port 32346,
  self-signed certificate, Steam ticket checked) and entry in the Hall
  through the game's own server name;
- two game clients in the same Hall exchanging positions, outfits and
  names; the "game data" of another player (also offline); favourites;
  gifts (sent, notified, picked up); battle challenges (Steam lobbies); the
  solo city while connected; the auto patrol (an offline player's avatar
  recruited for a parallel quest, rewards on its owner's next log-in);
- parties: creating one, finding it in the party search and joining it
  (both games list both members, on the HUD too); inviting a player, who is
  asked first; a parallel quest started by a party (the party gets a quest
  room and leaves the floor of the Hall; the quest itself runs between the
  games, through the leader's Steam lobby); the chat of the Hall, the
  player search and the ready checks before a quest;
- each player with a Hall key of its own.

The administration page was checked in a browser (log-in, Halls, auto
patrol, announcements, system gifts sent and withdrawn).

Covered by automated tests only: positions sent as news (with more than two
players, several areas, a crowd), position push, sequential Hall
filling, the refused log-ins (Steam ticket, Hall token), and the protections
of the "Security and privacy" section (one place for
each character, silent connections, favourites of players met only, limits
per address and per session).

Implemented, not yet verified in game: the announcements (bulletin board),
system gifts in the gift box, leaving a party, online battles between
parties (battle rooms matching two parties of the same size, the host's
Steam lobby passed to the others), the filters of the player search
(ignored), "thank you"s to partners, several Halls with many players, and
the game on Windows (xvredirect included).

Not provided: online events (World Tournament, event quests), see "Online
events".

Unknown requests show in the console (`[http] UNKNOWN` for the API,
`unsupported command` for the Hall servers) and, with `trace_packets`, in
`logs/` (`unhandled`); please include them in bug reports. Never publish
your `xvserver-data.json` or certificate key.

## Development

```bash
go test -race ./...
go vet ./...
sh xvredirect/wine-test.sh   # xvredirect under Wine (needs clang, lld, llvm-dlltool, wine)
```

The game's rules are kept apart from the network: `internal/hall` holds the
rules of the online Hall (players, parties, battle rooms, chat, gifts...)
without any byte or command number, and `internal/hallserver` turns the
game's messages into calls of those rules and their results into messages.
Every package speaks the same vocabulary, `internal/game`: accounts,
characters, Halls and items, and the records the game exchanges with both
the API and the Hall servers (character record, play record, gifts,
favorites). Each message is a Go struct whose fields are its binary layout;
the codec of `internal/wire` turns it into bytes. Besides the codec, only
the TCP framing (`internal/proto`) and the hot path of the avatar positions
handle bytes themselves. Golden tests (`testdata/*.golden` in `internal/api` and
`internal/hallserver`) record every answer the game gets, byte for byte, so
that a change of the code cannot change what the game receives unnoticed.
They are only written with `-update`, on purpose: in `internal/api` it only
adds the missing files; in `internal/hallserver` it rewrites them, for a
deliberate change of what the game receives.
Addresses in the game's code and other reverse-engineering notes are in
`docs/PROTOCOL.md`, not in the code.

| Path | Content |
|---|---|
| `cmd/xvserver` | command-line tool (serve, admin-password) |
| `xvredirect/` | the DLL given to the players: C source (no C runtime, no Windows SDK), settings template, build script (`build.sh`) and Wine test (`wine-test.sh`) |
| `internal/api` | HTTPS API: route table, one file per feature (log-in, Halls, characters, auto patrol, gifts, news, online events) |
| `internal/admin` | administration page (xvserv-admin) |
| `internal/game` | the shared vocabulary: accounts, characters, Halls, items, and the game's records (character record, play record, gifts, favorites) |
| `internal/hall` | rules of the online Hall: players and their Halls, characters, chat, favorites, gifts, parties, battle rooms, searches, avatar positions |
| `internal/hallserver` | the two Hall servers (RT/NRT), made together by `hallserver.New`: connections, log-in, command table, messages |
| `internal/session`, `internal/store` | in-memory sessions, saved state |
| `internal/limit` | the limits against floods: per address (IPv4 address or IPv6 /64), connections, request rates, log lines |
| `internal/steamticket` | offline Steam ticket verification |
| `internal/proto` | TCP framing and session encryption |
| `internal/wire` | the codec between Go structs and the game's binary layouts |
| `docs/PROTOCOL.md` | protocol notes |
| `scripts/` | release build (server and xvredirect) and launchers |
| `.github/workflows` | the same release build on GitHub, kept as artifacts of each run, and the container image; a tag `v*` publishes both as a release |
| `Dockerfile`, `docker-compose.yml` | container image of the server, and an example to run it |
