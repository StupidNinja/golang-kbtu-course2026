package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

const sessionJSON = `[{"result":"win","kills":20,"deaths":10,"assists":5}]`

func request(handler http.Handler, method, path, body string) *httptest.ResponseRecorder {
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(method, path, strings.NewReader(body)))
	return response
}

func readTaskResponse(t *testing.T, response *httptest.ResponseRecorder, code int) taskResponse {
	t.Helper()
	if response.Code != code {
		t.Fatalf("status = %d, want %d: %s", response.Code, code, response.Body)
	}
	if contentType := response.Header().Get("Content-Type"); contentType != "application/json" {
		t.Fatalf("Content-Type = %q", contentType)
	}
	var task taskResponse
	if err := json.Unmarshal(response.Body.Bytes(), &task); err != nil {
		t.Fatal(err)
	}
	return task
}

func waitSignal(t *testing.T, signal <-chan struct{}) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(3 * time.Second):
		t.Fatal("expected signal did not arrive")
	}
}

func TestHTTPTaskLifecycle(t *testing.T) {
	store := NewTaskStore()
	started := make(chan struct{})
	release := make(chan struct{})
	releaseWorker := sync.OnceFunc(func() { close(release) })
	pool, err := newWorkerPool(store, 2, 3, time.Minute, func(ctx context.Context, matches []Match) (Report, error) {
		close(started)
		<-release
		return analyzeMatches(ctx, matches)
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Stop)
	t.Cleanup(releaseWorker)
	handler := taskHandler(pool)
	requestContext, cancelRequest := context.WithCancel(context.Background())
	defer cancelRequest()
	post := httptest.NewRecorder()
	handler.ServeHTTP(post, httptest.NewRequestWithContext(requestContext, http.MethodPost, "/tasks", strings.NewReader(sessionJSON)))
	cancelRequest()
	accepted := readTaskResponse(t, post, http.StatusAccepted)
	if accepted.ID != 1 || accepted.Status != StatusQueued || accepted.Result != nil {
		t.Fatalf("unexpected acceptance: %+v", accepted)
	}
	waitSignal(t, started)
	task := readTaskResponse(t, request(handler, "GET", "/tasks/1", ""), http.StatusOK)
	if task.Status != StatusProcessing || task.Result != nil {
		t.Fatalf("unexpected processing response: %+v", task)
	}
	releaseWorker()
	pool.Stop()
	task = readTaskResponse(t, request(handler, "GET", "/tasks/1", ""), http.StatusOK)
	if task.Status != StatusCompleted || task.Result == nil || task.Result.TotalKills != 20 || task.Result.WinRate != 100 {
		t.Fatalf("unexpected report: %+v", task)
	}
}

func TestHTTPErrors(t *testing.T) {
	pool, err := NewWorkerPool(NewTaskStore(), 2, 3)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Stop)
	handler := taskHandler(pool)
	cases := []struct {
		name, method, path, input string
		status                    int
	}{
		{"malformed", "POST", "/tasks", "[{", 400},
		{"invalid", "POST", "/tasks", `[{"result":"win","kills":-1,"deaths":10,"assists":5}]`, 400},
		{"missing", "GET", "/tasks/42", "", 404},
		{"invalid ID", "GET", "/tasks/zero", "", 400},
		{"wrong method", "DELETE", "/tasks/42", "", 405},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			response := request(handler, tc.method, tc.path, tc.input)
			if response.Code != tc.status {
				t.Fatalf("status = %d, want %d: %s", response.Code, tc.status, response.Body)
			}
			if tc.status != 405 {
				body := readTaskResponse(t, response, tc.status)
				if body.Error == "" {
					t.Fatal("expected a meaningful error")
				}
			}
		})
	}
}

func TestHTTPConcurrentRequestsAndFullQueue(t *testing.T) {
	store := NewTaskStore()
	started := make(chan struct{}, 5)
	release := make(chan struct{})
	releaseWorkers := sync.OnceFunc(func() { close(release) })
	pool, err := newWorkerPool(store, 2, 3, time.Minute, func(ctx context.Context, matches []Match) (Report, error) {
		started <- struct{}{}
		<-release
		return analyzeMatches(ctx, matches)
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Stop)
	t.Cleanup(releaseWorkers)
	handler := taskHandler(pool)
	ids := make(map[int]bool)
	for i := 0; i < 2; i++ {
		task := readTaskResponse(t, request(handler, "POST", "/tasks", sessionJSON), 202)
		ids[task.ID] = true
		waitSignal(t, started)
	}

	responses := make(chan *httptest.ResponseRecorder, 4)
	for i := 0; i < cap(responses); i++ {
		go func() { responses <- request(handler, "POST", "/tasks", sessionJSON) }()
	}
	rejected := 0
	for i := 0; i < cap(responses); i++ {
		response := <-responses
		switch response.Code {
		case 202:
			task := readTaskResponse(t, response, 202)
			if ids[task.ID] || task.Status != StatusQueued {
				t.Fatalf("unexpected accepted task: %+v", task)
			}
			ids[task.ID] = true
		case 503:
			task := readTaskResponse(t, response, 503)
			if task.ID != 0 || task.Error != ErrQueueFull.Error() {
				t.Fatalf("unexpected rejection: %+v", task)
			}
			rejected++
		default:
			t.Fatalf("status = %d: %s", response.Code, response.Body)
		}
	}
	if len(ids) != 5 || rejected != 1 {
		t.Fatalf("got %d accepted and %d rejected", len(ids), rejected)
	}
	if _, err := store.Get(6); err == nil {
		t.Fatal("an unaccepted task was stored")
	}

	releaseWorkers()
	pool.Stop()
	for id := range ids {
		path := "/tasks/" + strconv.Itoa(id)
		task := readTaskResponse(t, request(handler, "GET", path, ""), 200)
		if task.ID != id || task.Status != StatusCompleted || task.Result == nil || task.Result.TotalKills != 20 {
			t.Fatalf("unexpected completed task: %+v", task)
		}
	}
}

func TestTaskProcessingTimeout(t *testing.T) {
	pool, err := newWorkerPool(NewTaskStore(), 2, 3, time.Millisecond, func(ctx context.Context, _ []Match) (Report, error) {
		<-ctx.Done()
		// A result arriving after the deadline must not be saved.
		return Report{TotalKills: 20}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Stop)
	handler := taskHandler(pool)
	readTaskResponse(t, request(handler, "POST", "/tasks", sessionJSON), 202)
	pool.Stop()
	task := readTaskResponse(t, request(handler, "GET", "/tasks/1", ""), 200)
	if task.Status != StatusFailed || task.Error != context.DeadlineExceeded.Error() || task.Result != nil {
		t.Fatalf("unexpected timed-out task: %+v", task)
	}
}

func TestGracefulShutdownDrainsQueue(t *testing.T) {
	store := NewTaskStore()
	started := make(chan struct{}, 3)
	release := make(chan struct{})
	releaseWorkers := sync.OnceFunc(func() { close(release) })
	pool, err := newWorkerPool(store, 2, 3, time.Minute, func(ctx context.Context, matches []Match) (Report, error) {
		started <- struct{}{}
		<-release
		return analyzeMatches(ctx, matches)
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Stop)
	t.Cleanup(releaseWorkers)
	handler := taskHandler(pool)
	for i := 0; i < 2; i++ {
		readTaskResponse(t, request(handler, "POST", "/tasks", sessionJSON), 202)
		waitSignal(t, started)
	}
	readTaskResponse(t, request(handler, "POST", "/tasks", sessionJSON), 202)
	pool.beginStop()
	if task := readTaskResponse(t, request(handler, "POST", "/tasks", sessionJSON), 503); task.Error != ErrPoolStopped.Error() {
		t.Fatalf("unexpected task rejection: %+v", task)
	}

	releaseWorkers()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := shutdownHTTP(ctx, &http.Server{}, pool); err != nil {
		t.Fatal(err)
	}
	waitSignal(t, pool.done)
	for id := 1; id <= 3; id++ {
		task, err := store.Get(id)
		if err != nil || task.Status != StatusCompleted {
			t.Fatalf("task %d did not finish: %+v, %v", id, task, err)
		}
	}
}

func TestShutdownTimeoutCancelsTasks(t *testing.T) {
	store := NewTaskStore()
	started := make(chan struct{}, 2)
	pool, err := newWorkerPool(store, 2, 3, time.Minute, func(ctx context.Context, _ []Match) (Report, error) {
		started <- struct{}{}
		<-ctx.Done()
		return Report{}, ctx.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Stop)
	t.Cleanup(pool.cancel)
	handler := taskHandler(pool)
	for i := 0; i < 2; i++ {
		readTaskResponse(t, request(handler, "POST", "/tasks", sessionJSON), 202)
		waitSignal(t, started)
	}
	readTaskResponse(t, request(handler, "POST", "/tasks", sessionJSON), 202)

	ctx, cancel := context.WithTimeout(context.Background(), 0)
	defer cancel()
	if err := shutdownHTTP(ctx, &http.Server{}, pool); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("shutdown error = %v, want a deadline error", err)
	}
	waitSignal(t, pool.done)
	for id := 1; id <= 3; id++ {
		task, err := store.Get(id)
		if err != nil || task.Status != StatusFailed || task.Error != context.Canceled.Error() {
			t.Fatalf("task %d was not canceled: %+v, %v", id, task, err)
		}
	}
}

func TestGracefulShutdownFinishesActiveHTTP(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EACCES) {
		t.Skipf("local TCP listener unavailable: %v", err)
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	address := "http://" + listener.Addr().String()
	pool, err := NewWorkerPool(NewTaskStore(), 2, 3)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Stop)

	started := make(chan struct{})
	release := make(chan struct{})
	releaseHandler := sync.OnceFunc(func() { close(release) })
	handler := taskHandler(pool)
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-release
		handler.ServeHTTP(w, r)
	})}
	t.Cleanup(func() { server.Close() })
	t.Cleanup(releaseHandler)
	serveDone := make(chan error, 1)
	go func() { serveDone <- server.Serve(listener) }()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", address+"/tasks/1", nil)
	if err != nil {
		t.Fatal(err)
	}
	clientResult := make(chan error, 1)
	go func() {
		response, err := http.DefaultClient.Do(req)
		if err == nil {
			defer response.Body.Close()
			_, err = io.Copy(io.Discard, response.Body)
			if err == nil && response.StatusCode != http.StatusNotFound {
				err = errors.New("expected 404 from the active request")
			}
		}
		clientResult <- err
	}()
	waitSignal(t, started)

	shutdownDone := make(chan error, 1)
	go func() { shutdownDone <- shutdownHTTP(ctx, server, pool) }()
	select {
	case err := <-serveDone:
		if !errors.Is(err, http.ErrServerClosed) {
			t.Fatalf("Serve returned %v", err)
		}
	case <-ctx.Done():
		t.Fatal("shutdown did not close the listening socket")
	}

	select {
	case err := <-shutdownDone:
		t.Fatalf("shutdown returned before the handler finished: %v", err)
	default:
	}
	releaseHandler()
	if err := <-clientResult; err != nil {
		t.Fatalf("active request did not finish: %v", err)
	}
	if err := <-shutdownDone; err != nil {
		t.Fatal(err)
	}
	waitSignal(t, pool.done)
}
