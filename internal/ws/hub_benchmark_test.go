package ws

import (
	"context"
	"encoding/binary"
	"fmt"
	"slices"
	"testing"
	"time"
)

// Populate before Run takes ownership. Replaying N joins here would benchmark
// presence notifications and could evict the first clients before timing starts.
func benchmarkHub(b *testing.B, n int) (*Hub, []*Client, context.Context) {
	b.Helper()
	h := NewHub(nil)
	clients := make([]*Client, n)
	for i := range clients {
		id := fmt.Sprintf("player-%04d", i)
		clients[i] = NewClient(h, nil, id, id)
		h.clients[clients[i]] = struct{}{}
	}
	ctx, cancel := context.WithCancel(b.Context())
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		h.Run(ctx)
	}()
	b.Cleanup(func() {
		cancel()
		<-stopped
	})
	return h, clients, ctx
}

func BenchmarkHub_Presence(b *testing.B) {
	for _, n := range []int{10, 100, 500} {
		b.Run(fmt.Sprintf("players=%d", n), func(b *testing.B) {
			h, _, ctx := benchmarkHub(b, n)
			for b.Loop() {
				snapshot, err := h.Presence(ctx)
				if err != nil || len(snapshot.Users) != n {
					b.Fatalf("users=%d, want %d, err=%v", len(snapshot.Users), n, err)
				}
			}
		})
	}
}

// One round includes enqueue, fan-out and reading every client queue. It
// excludes network writes. A missing recipient must fail the run, not speed it up.
func benchmarkBroadcast(b *testing.B, n int) {
	h, clients, _ := benchmarkHub(b, n)
	latencies := make([]time.Duration, b.N)
	stalled := time.NewTimer(5 * time.Second)
	defer stalled.Stop()
	b.ResetTimer()
	for i := range b.N {
		msg := make([]byte, 64)
		binary.BigEndian.PutUint64(msg, uint64(i))
		stalled.Reset(5 * time.Second)
		start := time.Now()
		if err := h.Broadcast(msg); err != nil {
			b.Fatal(err)
		}
		for _, client := range clients {
			select {
			case got := <-client.send:
				if len(got) != len(msg) || binary.BigEndian.Uint64(got) != uint64(i) {
					b.Fatalf("%s: unexpected payload on round %d", client.UserID, i)
				}
			case <-client.done:
				b.Fatalf("%s: disconnected on round %d", client.UserID, i)
			case <-stalled.C:
				b.Fatalf("%s: stalled on round %d", client.UserID, i)
			}
		}
		latencies[i] = time.Since(start)
	}
	b.StopTimer()
	slices.Sort(latencies)
	b.ReportMetric(float64(latencies[(95*b.N-1)/100].Nanoseconds()), "p95-ns")
	b.ReportMetric(float64(latencies[(99*b.N-1)/100].Nanoseconds()), "p99-ns")
	b.ReportMetric(float64(n)*float64(b.N)/b.Elapsed().Seconds(), "deliveries/s")
}
