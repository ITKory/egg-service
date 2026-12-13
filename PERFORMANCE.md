# EGGCORP performance notes

A click changes the score in Redis. The realtime processor then asks the WebSocket hub who is online before it broadcasts a state update. The hub used to sort the entire player list on every request, even between two consecutive clicks from the same player.

## Reusing the player list

The hub now keeps the sorted list until a player joins, leaves or is evicted because their queue filled. Each caller gets its own copy. Repeated reads still copy O(n) users, but no longer sort them. A registration that pushes a slow player out returns the corrected count. A connection dropped during registration gets an error.

Median time per call to `Hub.Presence` across three 300 ms runs with a stable set of players. Both versions use the same benchmark and Go toolchain. The baseline is the local working tree immediately before the cache change.

| Players | Sort on every read | Reuse sorted list | Allocations per call |
| ------: | -----------------: | ----------------: | -------------------: |
|      10 |           1.368 µs |          0.856 µs |                6 → 3 |
|     100 |          11.772 µs |          1.430 µs |                6 → 3 |
|     500 |          66.538 µs |          4.957 µs |                6 → 3 |

[Hub implementation](internal/ws/hub.go) · [Membership tests](internal/ws/presence_test.go) · [Benchmark](internal/ws/hub_benchmark_test.go)

## Delivery to real WebSocket clients

A local HTTP server runs the application’s WebSocket handler. Readers drain join notifications and wait for a synchronization frame. Each timed round sends one 64-byte JSON probe with a unique sequence number. The round ends when **every reader** has received the expected frame. A mismatch, timeout or closed connection fails the run. Each row covers 500 rounds.

| Connections | Verified deliveries | Deliveries/s | p95 to last reader | p99 to last reader |
| ----------: | ------------------: | -----------: | -----------------: | -----------------: |
|          10 |               5,000 |      183,310 |           0.128 ms |           0.200 ms |
|         100 |              50,000 |      383,951 |           0.304 ms |           0.812 ms |
|         500 |             250,000 |      346,184 |           1.856 ms |           3.535 ms |

A delivery counts one recipient receiving one message. Throughput is verified deliveries divided by benchmark time. Percentiles cover the time from publishing a probe through collecting the last reader’s result. There is only one broadcast in flight. The server and clients share the same Linux container. Real game updates include a player list and can be much larger. These measurements exclude Redis, gameplay logic, public network latency and TLS. They do not establish production capacity.

The [queue benchmark](internal/ws/hub_benchmark_test.go) separately checks 10,000 rounds in memory. Seeding clients before the hub starts avoids filling their queues with registration events. The previous fixture registered 1,000 clients without reading messages and timed only the enqueue. That benchmark could lose clients or fail with a full broadcast queue.

## Leaderboard reads

The existing repository fetches scores with one ZREVRANGE and resolves names with one HMGET. The [regression test](internal/store/leaderboard_test.go) checks that missing names preserve rank, empty results skip HMGET and the number of commands stays bounded. The comparison uses a test-only HGET loop on the same 1,000 named players.

| Requested rows | Commands, individual → batch | Individual mean | Batch mean |
| -------------: | ---------------------------: | --------------: | ---------: |
|             10 |                       11 → 2 |        0.317 ms |   0.145 ms |
|            100 |                      101 → 2 |        2.074 ms |   0.222 ms |
|          1,000 |                    1,001 → 2 |       18.936 ms |   0.848 ms |

These are repository-level timings against miniredis v2.38.0 on loopback. The public endpoint returns ten players. The larger cases exercise the repository directly. The read is two commands, so scores and names are not an atomic snapshot.

## Switching servers

[The reconnect test](cmd/server/replicas_test.go) starts two HTTP/WebSocket servers with separate hubs and a shared test store. The first player clicks once. After that server stops, the second server reports one click and no local connections. Reconnecting and clicking again brings the total to two. The new connection gets a different player ID and a fresh personal score.

A separate smoke run with two Linux processes and Redis 7.4.12 produced the same result. The game total and leaderboard are shared. Presence, live broadcasts and timed game events remain local to each process. Seamless session recovery and cross-server fan-out are outside this guarantee.

## Reproduce

Recorded 13 December 2026 on Apple M2, Linux arm64 via Docker Desktop, 2 CPUs, 512 MiB, Go 1.26.5, GOMAXPROCS=2. The container had loopback only. Follow the commands below to run on your own host. Results depend on the runtime, CPU scheduling and operating system. The WebSocket benchmark needs a file descriptor limit above 1,024.

```sh
make check
make race
make bench
make bench-ws
```

For CPU and allocation profiles of the in-memory fan-out path, keep the executable and results outside the repository.

```sh
profiles=$(mktemp -d)
go test -run '^$' -bench '^BenchmarkHub_Broadcast/players=500$' -benchtime=2s \
  -o "$profiles/ws.test" -cpuprofile "$profiles/cpu.pprof" -memprofile "$profiles/heap.pprof" ./internal/ws
go tool pprof -top "$profiles/ws.test" "$profiles/cpu.pprof"
go tool pprof -top -alloc_space "$profiles/ws.test" "$profiles/heap.pprof"
```

In the sampled queue run, channel selection accounted for 44.5% of CPU samples directly. Client construction accounted for 70.8% of sampled allocated bytes, including fixture setup across benchmark calibration runs. Profiling covers setup and teardown as well as timed work. Use the per-operation allocation counters when comparing the hot path.
