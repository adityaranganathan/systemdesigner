package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func testServer(t *testing.T) (*SystemStore, string, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	store := NewSystemStore(ctx)
	server := httptest.NewServer(RegisterRoutes(store, false))
	t.Cleanup(func() {
		cancel()
		server.Close()
		store.wait()
	})
	return store, server.URL, cancel
}

func request(base, method, path, body string, status int, result any) error {
	req, err := http.NewRequest(method, base+path, bytes.NewBufferString(body))
	if err != nil {
		return err
	}
	client := http.Client{Timeout: 3 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != status {
		message, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("%s %s: got %d, want %d, body %s", method, path, resp.StatusCode, status, message)
	}
	if result != nil {
		return json.NewDecoder(resp.Body).Decode(result)
	}
	return nil
}

func createTestSystem(base string) (string, error) {
	var created CreateSystemResponse
	err := request(base, "POST", "/api/systems", "", http.StatusCreated, &created)
	return created.ID, err
}

func openMetrics(base, id string) (*websocket.Conn, error) {
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(base, "http")+"/api/systems/"+id+"/metrics", nil)
	return conn, err
}

func existingRun(store *SystemStore, id string) <-chan struct{} {
	system := store.acquire(id)
	defer system.mu.Unlock()
	return system.runDone
}

func waitForRun(t *testing.T, run <-chan struct{}) {
	t.Helper()
	select {
	case <-run:
	case <-time.After(2 * time.Second):
		t.Fatal("simulation workers did not stop")
	}
}

func readResponses(conn *websocket.Conn, timeout time.Duration, count int) (string, error) {
	conn.SetReadDeadline(time.Now().Add(timeout))
	for {
		var message Message
		if err := conn.ReadJSON(&message); err != nil {
			return "", err
		}
		for _, metric := range message.Metrics {
			if metric.Name == "Responses" && metric.Value >= count {
				return message.NodeID, nil
			}
		}
	}
}

func TestIndependentSessionsFinishAndDisconnect(t *testing.T) {
	store, base, _ := testServer(t)
	const visitors = 6
	runtime.GC()
	var before runtime.MemStats
	runtime.ReadMemStats(&before)
	initialGoroutines := runtime.NumGoroutine()
	ready := make(chan error, visitors)
	var wg sync.WaitGroup

	for i := 0; i < visitors; i++ {
		wg.Add(1)
		go func(visitor int) {
			defer wg.Done()
			id, err := createTestSystem(base)
			if err != nil {
				ready <- err
				return
			}
			path := "/api/systems/" + id
			var graph GetSystemResponse
			if err := request(base, "GET", path, "", http.StatusOK, &graph); err != nil {
				ready <- err
				return
			}
			conn, err := openMetrics(base, id)
			if err != nil {
				ready <- err
				return
			}
			defer conn.Close()
			if err := request(base, "PUT", path+"/start", "", http.StatusOK, nil); err != nil {
				ready <- err
				return
			}
			run := existingRun(store, id)
			count := 1
			if visitor == 0 {
				count = NumRequests
			}
			nodeID, err := readResponses(conn, 16*time.Second, count)
			if err != nil {
				ready <- err
				return
			}
			owned := false
			for _, node := range graph.Nodes {
				if node.ID == nodeID && node.Data.Type == ClientType {
					owned = true
				}
			}
			if !owned {
				ready <- fmt.Errorf("session %s received metrics for node %s", id, nodeID)
				return
			}
			conn.Close()
			select {
			case <-run:
				ready <- nil
			case <-time.After(2 * time.Second):
				ready <- fmt.Errorf("session %s did not stop after disconnect", id)
			}
		}(i)
	}

	for i := 0; i < visitors; i++ {
		if err := <-ready; err != nil {
			t.Error(err)
		}
	}
	wg.Wait()
	store.sockets.Wait()
	if len(store.slots) != 0 {
		t.Errorf("simulation slots still in use: %d", len(store.slots))
	}

	now := time.Now()
	store.mu.Lock()
	store.expireLocked(now.Add(idleTTL + time.Minute))
	count := len(store.systems)
	store.mu.Unlock()
	if count != 0 {
		t.Errorf("retained %d expired sessions", count)
	}

	http.DefaultTransport.(*http.Transport).CloseIdleConnections()
	runtime.GC()
	var after runtime.MemStats
	runtime.ReadMemStats(&after)
	finalGoroutines := runtime.NumGoroutine()
	t.Logf("after expiry: goroutines %d to %d, live heap %d to %d bytes",
		initialGoroutines, finalGoroutines, before.HeapAlloc, after.HeapAlloc)
	if finalGoroutines > initialGoroutines+12 || after.HeapAlloc > before.HeapAlloc+(8<<20) {
		t.Error("resources did not return close to their starting level")
	}
}

func TestRefreshReconnectRetainsGraphAndShutdownStopsWorkers(t *testing.T) {
	store, base, cancel := testServer(t)
	id, err := createTestSystem(base)
	if err != nil {
		t.Fatal(err)
	}
	path := "/api/systems/" + id
	var added NodeResponse
	if err := request(base, "POST", path+"/nodes", `{"type":"server"}`, 201, &added); err != nil {
		t.Fatal(err)
	}

	var conn *websocket.Conn
	for i := 0; i < 10; i++ {
		newConn, err := openMetrics(base, id)
		if err != nil {
			t.Fatal(err)
		}
		if conn != nil {
			conn.Close()
		}
		conn = newConn
		var graph GetSystemResponse
		if err := request(base, "GET", path, "", 200, &graph); err != nil {
			t.Fatal(err)
		}
		if len(graph.Nodes) != 6 {
			t.Fatalf("refresh lost graph changes: %v", graph.Nodes)
		}
	}
	defer conn.Close()
	if err := request(base, "PUT", path+"/start", "", 200, nil); err != nil {
		t.Fatal(err)
	}
	oldRun := existingRun(store, id)
	if err := request(base, "PUT", path+"/start", "", 200, nil); err != nil {
		t.Fatal(err)
	}
	waitForRun(t, oldRun)
	run := existingRun(store, id)
	cancel()
	waitForRun(t, run)
	conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	for {
		_, _, err := conn.ReadMessage()
		if err == nil {
			continue
		}
		if !websocket.IsCloseError(err, websocket.CloseGoingAway) {
			t.Fatalf("wanted graceful WebSocket close, got %v", err)
		}
		break
	}

	_, newBase, _ := testServer(t)
	if err := request(newBase, "GET", path, "", 404, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := createTestSystem(newBase); err != nil {
		t.Fatal(err)
	}
}

func TestInvalidInputsAndDeletedEdges(t *testing.T) {
	_, base, _ := testServer(t)
	id, err := createTestSystem(base)
	if err != nil {
		t.Fatal(err)
	}
	path := "/api/systems/" + id
	var graph GetSystemResponse
	for _, test := range []struct {
		method, path, body string
		status             int
		result             any
	}{
		{"GET", "/api/healthz", "", 204, nil},
		{"PUT", "/api/systems/missing/start", "", 404, nil},
		{"POST", path + "/nodes", `{"type":"unknown"}`, 400, nil},
		{"POST", path + "/nodes", strings.Repeat("x", 4097), 400, nil},
		{"POST", path + "/edges", `{"source":"missing","target":"missing"}`, 400, nil},
		{"PATCH", path + "/nodes/missing", `{"x":1,"y":1}`, 404, nil},
		{"GET", path, "", 200, &graph},
	} {
		if err := request(base, test.method, test.path, test.body, test.status, test.result); err != nil {
			t.Fatal(err)
		}
	}
	for _, node := range graph.Nodes {
		if node.Data.Type == LoadBalancerType {
			edge := fmt.Sprintf(`{"source":%q,"target":%q}`, node.ID, node.ID)
			if err := request(base, "POST", path+"/edges", edge, 400, nil); err != nil {
				t.Fatal(err)
			}
			if err := request(base, "DELETE", path+"/nodes?id="+node.ID, "", 200, nil); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := request(base, "GET", path, "", 200, &graph); err != nil {
		t.Fatal(err)
	}
	if len(graph.Edges) != 0 {
		t.Fatalf("dangling edges: %v", graph.Edges)
	}
	if err := request(base, "PUT", path+"/start", "", 200, nil); err != nil {
		t.Fatal(err)
	}
}
