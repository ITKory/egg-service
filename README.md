# EGGCORP · Chaos Egg Service

Everyone clicks the same egg. Each accepted click adds one to the shared total and one to the player's score. Every 100 clicks, the server announces an evolution. Timed events can send the egg drifting across the screen or interrupt play with paperwork.

This Go service runs the multiplayer game for the [EGGCORP web client](https://github.com/ITKory/egg-front). It serves HTTP snapshots, broadcasts live updates over WebSockets and stores the counter and leaderboard in Redis.

[Play EGGCORP](http://l8s0w4sgc0kckows848w4co4.95.79.101.227.sslip.io/) · [Linux benchmarks and methodology](PERFORMANCE.md) · [Slow client test](internal/ws/presence_test.go) · [Reconnect across servers](cmd/server/replicas_test.go) · [Leaderboard queries](internal/store/leaderboard_test.go)

## Run locally

### Go on the host

Use Go 1.26.5 or later, Make and Redis 6.2 or later. From the repository root, start Redis with Docker Compose. Once Redis is ready, run the service.

```sh
docker compose up -d redis
REDIS_ADDR=localhost:16379 make run
```

If Redis is already running at `localhost:6379`, just run `make run`. The server creates its Redis keys on demand. No migrations are required.

Check the server from a second terminal.

```sh
curl http://localhost:8080/ready
curl http://localhost:8080/api/state
```

The [web client](https://github.com/ITKory/egg-front) uses `http://localhost:8080` and `ws://localhost:8080/ws` by default.

### Go and Redis in Docker Compose

Start both services and check readiness once the backend is running.

```sh
docker compose up -d --build
curl http://localhost:48080/ready
```

Compose exposes the service on **port 48080** and keeps Redis data in a named volume. Set these variables in the web client's `.env.local` before starting it.

```dotenv
NEXT_PUBLIC_CHAOS_EGG_API_URL=http://localhost:48080
NEXT_PUBLIC_CHAOS_EGG_WS_URL=ws://localhost:48080/ws
```

Open the game in two tabs and click the egg in one. Both tabs should show the new total and the same leaderboard.

## HTTP API

All routes use `GET`.

| Path | Response |
| --- | --- |
| `/api/state` | Global `clicks`, `activeEvent` (or `null`), `connectedUsers` and `users` |
| `/api/leaderboard` | Top 10 entries under `leaderboard`, each with `rank`, `userId`, `score` and an optional `username` |
| `/api/wins` | Top 10 under `leaderboard`, each with `rank`, `userId`, `username` and `wins` |
| `/live` | Process liveness |
| `/ready` | HTTP 200 if Redis answers `PING`, otherwise 503 |
| `/health` | Alias for `/ready` |
| `/ws` | WebSocket upgrade |

## WebSocket protocol

Connect to `/ws` and wait for `welcome`. Each connection gets a new `userId` and a generated `username`, including on reconnect. Fetch `/api/state` and `/api/leaderboard` to populate the initial view. If an event is in progress, use `activeEvent.expiresAt` to show the remaining time.

Send each command as a separate JSON message.

```json
{"type":"click"}
```

```json
{"type":"emote","data":{"emote":"🔥"}}
```

Server messages carry a `type` and a `data` object. The [message definitions](internal/ws/message.go) describe the complete payloads.

| Type | What the client receives |
| --- | --- |
| `welcome` | Your player ID and name, local presence and the latest `relay` snapshot when available |
| `relay_update` | Cross-server `clickCount`, `charge`, `target`, `handoffs`, `tier` and `nextDrop` in seconds. `passFrom` identifies the last player while a pass is available. |
| `state_update` | Global `clickCount`, the clicking player's `userId`, `username` and `userClicks`, presence and the latest leaderboard |
| `user_connected`, `user_disconnected` | The player who joined or left and the updated player list |
| `presence_update` | A refreshed player count and list |
| `emote` | An emote and the player who sent it |
| `event` | An `EVOLUTION` milestone at each multiple of 100 global clicks |
| `event_start` | The timed event's `code`, `name`, `message` and `duration` in seconds |
| `vote_update` | Current poll ID, revision, counts, blocked emoji and latest change. `welcome.votes` includes the initial tally when available. |
| `challenge_state` | Private game state, allowed controls, progress, timing and any medal confirmation |
| `win_update` | A player completed a live challenge. Refresh `/api/wins` for the standings. |
| `event_end` | The code of the event that just ended |

Every connected client receives `state_update`. Update your personal score only when `data.userId` matches the ID from `welcome`.

### Connection limits

- Allow at least 50 ms between clicks and 500 ms between emotes. Faster commands are dropped.
- Keep messages within 512 bytes and emotes within 16 Unicode code points.
- Each connection allows 30 messages per second with a burst of 40. Sustained flooding or five consecutive invalid messages closes the connection with a policy violation.

### Timed events

Send `{"type":"event_vote","data":{"emote":"🔥","poll":0}}` with the current poll number (initially zero). Each connection has one changeable ballot. At the next 30-second tick the [scheduler](internal/game/votes.go) chooses the most popular eligible event, breaking ties randomly. The last event is excluded. A new poll starts with each event. Votes are local to a server and last until that poll closes. Ordinary reactions never cast votes.

Without votes, every 30 seconds the [event engine](internal/game/event_engine.go) has a 60% chance to start an event. After a miss, the next attempt always succeeds. The server chooses from the [event registry](internal/game/events.go) by weight and skips the previous event. Timed events never overlap.

| Code | Name | Duration | Web client effect |
| --- | --- | ---: | --- |
| `GRAVITY_FAIL` | Gravity Failure | 15 s | The egg drifts away |
| `INVERSION` | Inversion | 10 s | The screen colors invert |
| `BUREAUCRACY` | Bureaucracy | 20 s | A user agreement interrupts play |
| `CHAOS` | Chaos | 12 s | The panels shake |
| `ECHO` | Echo Chamber | 10 s | Clicks leave a trail of eggs |
| `SIGNAL_LOSS` | Signal Loss | 9 s | Strips of interference drift across the screen |
| `PORTAL` | Split Horizon | 12 s | Twin portals open |
| `NIGHT_SHIFT` | Night Shift | 14 s | Stars and spotlights appear |
| `THEME_SURGE` | Theme Surge | 16 s | Each theme runs its own challenge |

Theme Surge has a base weight of 20%. Every player on the same server gets the same start and end time. The server chooses the rules for each player's current theme. Switching themes keeps the original deadline. Each accepted click still earns one point.

### Challenges and medals

1. Send `challenge_open` with `data` containing `theme`, `preview` and a short string `view` to correlate responses. A live game requires an active Theme Surge. A preview runs in a separate practice slot.
2. For each input, echo `roundId`, `view`, `theme` and `preview` from `challenge_state`. Send an ordinary `click` for egg-based games or `challenge_action` with a one-based `pad` for switches, nodes and snacks. Use `challenge_sync` to refresh after `refreshMs`. Go owns the game clock, targets, combo expiry and success conditions.
3. The [processor](internal/game/challenges.go) checks accepted taps and button positions. The first live completion per guest and round earns one win and a collectible medal for that theme. The [Redis script](internal/store/wins.go) records both counters and a five-minute claim key atomically. Bounded retries survive the end of the round while the server is running. Click rankings stay independent.

Wins are shared across replicas through Redis. Reconnecting starts a new guest identity. Existing rows remain in the ranking for as long as Redis retains them.

## Hatch Relay across servers

Each tap earns one charge. A different player taking over within two seconds earns three instead. Go considers the latest 20 accepted hits younger than ten seconds. Both ends of a pass must still be in that window. At 20 charge the egg hatches into **Gold**, or **Nova** with at least three passes. A pass never adds points to a player's personal score.

1. The [click script](internal/store/game_repository.go) appends the exact global total and connection ID to `game:relay` in the same Redis operation as the score updates. Redis assigns the stream timestamp. The log retains 1,024 entries per key prefix.
2. Each process reads the [stream](internal/store/relay.go) independently. `XREAD` blocks on its own cursor so every replica sees every hit. On startup or recovery, `XREVRANGE` loads only the latest 20, oldest first after reversal. The worker samples Redis time and advances it using Go’s monotonic clock between samples.
3. A single goroutine owns the [fixed-size ring](internal/game/relay.go). A gap in the global sequence breaks the handoff chain. Expiry continues while reads are blocked. A 100 ms tick sends changed snapshots only and retries the latest state if the hub is busy.
4. The [hub](internal/ws/hub.go) includes the current relay in `welcome`. During recovery it can send a private `restoredScore` from a batched `ZMSCORE`, including players outside the top ten. A reconnect still creates a fresh player.

Try two processes against the same Redis database and key prefix. Start the second with `SERVER_ADDR=:8081 REDIS_ADDR=localhost:16379 make run`. Connect a WebSocket to each port and alternate eight `click` messages over four seconds. Both sockets should see `tier: "nova"` and `charge: 20`, followed by an idle meter ten seconds after the last hit. Timing may differ by a refresh tick and network latency.

[Window and recovery tests](internal/game/relay_test.go) · [Stream and scoring tests](internal/store/relay_test.go)

## How a click reaches other players

1. The [WebSocket adapter](internal/ws) decodes a command and attaches the connection's player ID and name.
2. The [realtime processor](internal/game/realtime.go) sends the typed command to the [game service](internal/game/service.go), which enforces the click interval.
3. The [Redis repository](internal/store/game_repository.go) checks key types and updates the global total, player score and display name in one Lua script. The service reads the totals directly from Redis.
4. The processor reads the top 10 and requests a player list from the [hub](internal/ws/hub.go). The hub reuses the sorted list until membership changes. It disconnects clients whose outgoing queues fill so other players keep receiving updates.

**Running multiple servers.** Processes that share Redis and a key prefix share the total, leaderboard and Hatch Relay. Each instance owns its own presence, chat reactions, activity feed and random events. Remote rankings refresh on the client’s next leaderboard read. Both scores and history depend on Redis persistence.

The [server entry point](cmd/server/main.go) wires the adapters together and coordinates shutdown of the HTTP server, hub, command processor, relay and event engine through context cancellation. The game package is independent of HTTP, WebSockets, Redis and Zap.

| Package | Responsibility |
| --- | --- |
| [internal/api](internal/api) | HTTP snapshots, leaderboard and health checks |
| [internal/config](internal/config) | Environment variables and validation |
| [internal/server](internal/server) | HTTP timeouts and graceful shutdown |
| [internal/middleware](internal/middleware) | Request IDs, access logs with status and duration, CORS and panic recovery |
| [internal/logging](internal/logging) | Shared Zap logger and adapter for game events |

## Configuration

The [configuration loader](internal/config/config.go) reads environment variables at startup. Timeouts accept positive Go durations such as `500ms`, `3s` or `1m`.

| Variable | Default | Purpose |
| --- | --- | --- |
| `SERVER_ADDR` | Unset | Full listen address, such as `127.0.0.1:8080`. Overrides both port variables |
| `SERVER_PORT` | `8080` | HTTP and WebSocket port. Falls back to `PORT` before using the default |
| `SERVER_READ_HEADER_TIMEOUT` | `5s` | Read request headers |
| `SERVER_READ_TIMEOUT` | `15s` | Read the complete request |
| `SERVER_WRITE_TIMEOUT` | `15s` | Write the response |
| `SERVER_IDLE_TIMEOUT` | `60s` | Wait for the next keep-alive request |
| `SERVER_SHUTDOWN_TIMEOUT` | `10s` | Graceful shutdown deadline |
| `SERVER_MAX_HEADER_BYTES` | `65536` | Maximum request header size in bytes |
| `HEALTH_CHECK_TIMEOUT` | `1s` | Readiness probe deadline |
| `REDIS_ADDR` | `localhost:6379` | Redis host and port |
| `REDIS_PASSWORD` | Empty | Redis password |
| `REDIS_DB` | `0` | Redis database number |
| `REDIS_KEY_PREFIX` | Empty | Key namespace for isolating environments |
| `REDIS_CONNECT_TIMEOUT` | `10s` | Initial Redis connection and ping |
| `REDIS_DIAL_TIMEOUT` | `5s` | Establish a Redis connection |
| `REDIS_READ_TIMEOUT` | `3s` | Read a Redis response |
| `REDIS_WRITE_TIMEOUT` | `3s` | Write a Redis command |
| `HTTP_ALLOWED_ORIGINS` | Host defaults below | Comma-separated HTTP CORS origins |
| `WS_ALLOWED_ORIGINS` | Host defaults below | Comma-separated WebSocket origins |
| `APP_ENV` | `development` | `production` and `prod` select JSON logging by default |
| `LOG_LEVEL` | `info` | Zap log level |
| `LOG_FORMAT` | Automatic | Set to `console` or `json` to override the environment default |

The published EGGCORP API accepts its paired web frontend by default. This exception is scoped to the exact API host in `cmd/server/main.go`. The proxy must preserve the public `Host` header. Other hosts default to `http://localhost:3000,http://127.0.0.1:3000`.

For a different deployment, set both variables on the backend, including when using Compose. Each nonempty list replaces its own defaults. Use the frontend origin with its scheme and optional port, without a path or trailing slash.

```env
HTTP_ALLOWED_ORIGINS=https://game.example.org
WS_ALLOWED_ORIGINS=https://game.example.org
```

## Development commands

| Command | Action |
| --- | --- |
| `make run` | Run the service locally |
| `make build` | Build `bin/egg-service` |
| `make check` | Check formatting and module tidiness, verify dependencies, run vet and tests. Leaves source files, `go.mod` and `go.sum` unchanged |
| `make race` | Run tests with the Go race detector |
| `make bench` | Benchmark presence snapshots, hub queues and leaderboard reads using miniredis |
| `make bench-ws` | Send 500 messages to each of 10, 100 and 500 loopback WebSocket clients |
| `make lint` | Run `golangci-lint`. Requires the executable on your path |

See [performance notes](PERFORMANCE.md) for Linux measurements, benchmark methodology and limitations.
