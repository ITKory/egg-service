package ws

import (
	"bytes"
	"context"
	"fmt"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// Exercise the HTTP upgrade, production hub and socket pumps over loopback.
// Each round ends only after every peer has received this exact frame.
func BenchmarkWebSocketDelivery(b *testing.B) {
	for _, n := range []int{10, 100, 500} {
		b.Run(fmt.Sprintf("players=%d", n), func(b *testing.B) {
			deliver := loopbackDelivery(b, n)
			var latencies []time.Duration
			for b.Loop() {
				frame := []byte(fmt.Sprintf(`{"type":"probe","seq":"%039d"}`, len(latencies)))
				start := time.Now()
				deliver(frame)
				latencies = append(latencies, time.Since(start))
			}
			slices.Sort(latencies)
			b.ReportMetric(float64(latencies[(95*b.N-1)/100].Microseconds()), "p95-us")
			b.ReportMetric(float64(latencies[(99*b.N-1)/100].Microseconds()), "p99-us")
			b.ReportMetric(float64(n)*float64(b.N)/b.Elapsed().Seconds(), "deliveries/s")
		})
	}
}

func loopbackDelivery(b *testing.B, n int) func([]byte) {
	b.Helper()
	h := NewHub(nil)
	ctx, cancel := context.WithCancel(b.Context())
	server := httptest.NewServer(Handler(h, HandlerConfig{}))
	var workers sync.WaitGroup
	workers.Go(func() { h.Run(ctx) })
	b.Cleanup(func() {
		cancel()
		server.Close()
		workers.Wait()
	})

	syncFrame := []byte(`{"type":"sync"}`)
	inbox := make([]<-chan []byte, n)
	url := "ws" + strings.TrimPrefix(server.URL, "http")
	for i := range inbox {
		conn, _, err := websocket.DefaultDialer.DialContext(ctx, url, nil)
		if err != nil {
			b.Fatalf("connect player %d: %v", i, err)
		}
		b.Cleanup(func() { _ = conn.Close() })
		// The upgrade completes before hub registration does. Wait for
		// welcome so the last connection cannot miss the sync frame.
		if err := conn.SetReadDeadline(time.Now().Add(10 * time.Second)); err != nil {
			b.Fatal(err)
		}
		if _, _, err := conn.ReadMessage(); err != nil {
			b.Fatalf("welcome for player %d: %v", i, err)
		}
		if err := conn.SetReadDeadline(time.Time{}); err != nil {
			b.Fatal(err)
		}

		frames := make(chan []byte, 1)
		inbox[i] = frames
		workers.Go(func() {
			defer close(frames)
			synced := false
			for {
				_, data, err := conn.ReadMessage()
				if err != nil {
					return
				}
				if !synced {
					if !bytes.Equal(data, syncFrame) {
						continue // joins during setup
					}
					synced = true
				}
				select {
				case frames <- data:
				case <-ctx.Done():
					return
				}
			}
		})
	}

	timer := time.NewTimer(10 * time.Second)
	b.Cleanup(func() { timer.Stop() })
	deliver := func(frame []byte) {
		timer.Reset(10 * time.Second)
		if err := h.Broadcast(frame); err != nil {
			b.Fatal(err)
		}
		for i, frames := range inbox {
			select {
			case got, ok := <-frames:
				if !ok || !bytes.Equal(got, frame) {
					b.Fatalf("player %d disconnected or received an unexpected frame", i)
				}
			case <-timer.C:
				b.Fatalf("player %d timed out", i)
			}
		}
	}

	deliver(syncFrame)
	return deliver
}
