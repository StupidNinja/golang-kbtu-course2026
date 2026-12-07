package main

import (
	"context"
	"errors"
	"math"
	"sync"
	"testing"
	"time"
)

func TestCreateTask(t *testing.T) {
	store := NewTaskStore()
	task, err := store.Create(sampleMatches())
	if err != nil {
		t.Fatal(err)
	}
	if task.ID != 1 {
		t.Errorf("first ID: got %d, want 1", task.ID)
	}
	if task.Status != StatusPending {
		t.Errorf("got status %s, want pending", task.Status)
	}
	if len(task.Input) != 3 || task.Input[0].Kills != 18 {
		t.Errorf("wrong input: %+v", task.Input)
	}
	if task.Result != (Report{}) {
		t.Error("new task should not have a report")
	}
	second, err := store.Create([]Match{{Result: "draw"}})
	if err != nil {
		t.Fatal(err)
	}
	if second.ID != 2 {
		t.Errorf("second ID: got %d, want 2", second.ID)
	}
}

func TestCreateInvalid(t *testing.T) {
	tests := []struct {
		name    string
		matches []Match
	}{
		{"nil", nil},
		{"empty", []Match{}},
		{"missing result", []Match{{}}},
		{"unknown result", []Match{{Result: "other"}}},
		{"negative kills", []Match{{Result: "win", Kills: -1}}},
		{"negative deaths", []Match{{Result: "win", Deaths: -1}}},
		{"negative assists", []Match{{Result: "win", Assists: -1}}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			store := NewTaskStore()
			_, err := store.Create(test.matches)
			if err == nil {
				t.Fatal("expected validation error")
			}
			_, err = store.Get(1)
			if err == nil {
				t.Error("invalid task was saved")
			}
			task, err := store.Create(sampleMatches())
			if err != nil {
				t.Fatal(err)
			}
			if task.ID != 1 {
				t.Error("invalid input consumed an ID")
			}
		})
	}
}

func TestGetTask(t *testing.T) {
	store := NewTaskStore()
	created, err := store.Create(sampleMatches())
	if err != nil {
		t.Fatal(err)
	}
	got, err := store.Get(created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != created.ID || got.Status != StatusPending {
		t.Errorf("wrong task: %+v", got)
	}
	if len(got.Input) != 3 || got.Input[0].Kills != 18 {
		t.Errorf("wrong stored input: %+v", got.Input)
	}
}

func TestTaskNotFound(t *testing.T) {
	store := NewTaskStore()
	_, err := store.Get(42)
	if err == nil {
		t.Error("expected Get error for unknown ID")
	}
	_, err = store.Process(42)
	if err == nil {
		t.Error("expected Process error for unknown ID")
	}
}

func TestTaskStart(t *testing.T) {
	task := Task{Status: StatusPending}
	if err := task.start(); err != nil {
		t.Fatal(err)
	}
	if task.Status != StatusProcessing {
		t.Errorf("got status %s, want processing", task.Status)
	}
	if err := task.start(); err == nil {
		t.Error("expected error when starting twice")
	}
	if task.Status != StatusProcessing {
		t.Error("invalid start changed status")
	}
}

func TestProcessTask(t *testing.T) {
	store := NewTaskStore()
	created, err := store.Create(sampleMatches())
	if err != nil {
		t.Fatal(err)
	}
	task, err := store.Process(created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if task.Status != StatusCompleted {
		t.Errorf("got status %s, want completed", task.Status)
	}
	want := Report{MatchCount: 3, Wins: 2, Losses: 1, TotalKills: 48, TotalDeaths: 36,
		TotalAssists: 18, AverageKills: 16, AverageDeaths: 12, AverageAssists: 6}
	if math.Abs(task.Result.WinRate-200.0/3.0) > 1e-9 {
		t.Errorf("wrong win rate: %f", task.Result.WinRate)
	}
	// Процент проверен с допуском; остальные поля здесь сравниваются точно.
	want.WinRate = task.Result.WinRate
	if task.Result != want {
		t.Errorf("got report %+v, want %+v", task.Result, want)
	}
	saved, err := store.Get(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Status != StatusCompleted || saved.Result != task.Result {
		t.Error("completed report was not saved")
	}
}

func TestProcessOverflow(t *testing.T) {
	store := NewTaskStore()
	created, err := store.Create([]Match{{Result: "win", Kills: math.MaxInt}, {Result: "win", Kills: 1}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.Process(created.ID)
	if err == nil {
		t.Fatal("expected overflow error")
	}
	saved, err := store.Get(created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Status != StatusFailed {
		t.Errorf("got status %s, want failed", saved.Status)
	}
	if saved.Result != (Report{}) {
		t.Error("failed task contains a report")
	}
}

func TestRepeatProcessing(t *testing.T) {
	tests := []struct {
		name    string
		matches []Match
		failed  bool
	}{
		{"completed", sampleMatches(), false},
		{"failed", []Match{{Result: "win", Kills: math.MaxInt}, {Result: "win", Kills: 1}}, true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			store := NewTaskStore()
			created, err := store.Create(test.matches)
			if err != nil {
				t.Fatal(err)
			}
			before, err := store.Process(created.ID)
			if (err != nil) != test.failed {
				t.Fatalf("unexpected first processing error: %v", err)
			}
			_, err = store.Process(created.ID)
			if err == nil {
				t.Fatal("expected error when processing twice")
			}
			after, err := store.Get(created.ID)
			if err != nil {
				t.Fatal(err)
			}
			if after.Status != before.Status || after.Result != before.Result {
				t.Error("repeat processing changed saved task")
			}
		})
	}
}

func TestIndependentTasks(t *testing.T) {
	store := NewTaskStore()
	first, err := store.Create(sampleMatches())
	if err != nil {
		t.Fatal(err)
	}
	second, err := store.Create([]Match{{Result: "draw"}})
	if err != nil {
		t.Fatal(err)
	}
	first, err = store.Process(first.ID)
	if err != nil {
		t.Fatal(err)
	}
	second, err = store.Get(second.ID)
	if err != nil {
		t.Fatal(err)
	}
	if second.Status != StatusPending || second.Result != (Report{}) {
		t.Error("processing first task changed second task")
	}
	second, err = store.Process(second.ID)
	if err != nil {
		t.Fatal(err)
	}
	if first.ID == second.ID {
		t.Error("task IDs must be unique")
	}
	if second.Result != (Report{MatchCount: 1, Draws: 1}) {
		t.Errorf("wrong second report: %+v", second.Result)
	}
	saved, err := store.Get(first.ID)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Result != first.Result || len(saved.Input) != 3 {
		t.Error("processing second task changed first task")
	}
}

func TestTaskCopies(t *testing.T) {
	store := NewTaskStore()
	input := sampleMatches()
	created, err := store.Create(input)
	if err != nil {
		t.Fatal(err)
	}
	input[0].Kills = 999
	if created.Input[0].Kills != 18 {
		t.Error("Create returned a task sharing the caller's input slice")
	}
	created.Input[1].Kills = 999
	created.Status = StatusCompleted
	saved, err := store.Get(created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Input[0].Kills != 18 || saved.Input[1].Kills != 10 || saved.Status != StatusPending {
		t.Error("caller changed task after Create")
	}
	saved.Input[0].Kills = 888
	processed, err := store.Process(created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if processed.Result.TotalKills != 48 {
		t.Error("Get returned shared input")
	}
	processed.Input[0].Kills = 777
	processed.Result.TotalKills = 777
	processed.Status = StatusPending
	saved, err = store.Get(created.ID)
	if err != nil {
		t.Fatal(err)
	}
	saved.Result.TotalKills = 666
	again, err := store.Get(created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if again.Input[0].Kills != 18 || again.Result.TotalKills != 48 || again.Status != StatusCompleted {
		t.Error("returned task changed saved input, report or status")
	}
}

func TestWorkerPoolProcessesTasksAsynchronously(t *testing.T) {
	store := NewTaskStore()
	first, err := store.Create(sampleMatches())
	if err != nil {
		t.Fatal(err)
	}
	second, err := store.Create([]Match{{Result: ResultDraw}})
	if err != nil {
		t.Fatal(err)
	}

	started := make(chan struct{}, 2)
	release := make(chan struct{})
	pool, err := newWorkerPool(store, 2, 3, DefaultTaskTimeout, func(ctx context.Context, matches []Match) (Report, error) {
		started <- struct{}{}
		<-release
		return analyzeMatches(ctx, matches)
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := pool.Submit(first.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("worker did not start")
	}
	queued, err := store.Get(first.ID)
	if err != nil {
		t.Fatal(err)
	}
	if queued.Status != StatusProcessing {
		t.Fatalf("status = %s, want processing", queued.Status)
	}
	if err := pool.Submit(second.ID); err != nil {
		t.Fatal(err)
	}
	close(release)
	pool.Stop()
	for _, id := range []int{first.ID, second.ID} {
		task, err := store.Get(id)
		if err != nil {
			t.Fatal(err)
		}
		if task.Status != StatusCompleted || task.Result.MatchCount == 0 {
			t.Fatalf("task not completed correctly: %+v", task)
		}
	}
}

func TestWorkerPoolRunsTwoTasksAtOnce(t *testing.T) {
	store := NewTaskStore()
	started := make(chan struct{}, 2)
	release := make(chan struct{})
	pool, err := newWorkerPool(store, 2, 3, DefaultTaskTimeout, func(ctx context.Context, matches []Match) (Report, error) {
		started <- struct{}{}
		<-release
		return analyzeMatches(ctx, matches)
	})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		task, err := store.Create(sampleMatches())
		if err != nil {
			t.Fatal(err)
		}
		if err := pool.Submit(task.ID); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 2; i++ {
		select {
		case <-started:
		case <-time.After(time.Second):
			close(release)
			pool.Stop()
			t.Fatal("both workers did not start before either task was released")
		}
	}
	close(release)
	pool.Stop()
}

func TestWorkerPoolDemo(t *testing.T) {
	const workerCount = 2
	const queueCapacity = 3
	const taskCount = workerCount + queueCapacity + 1

	store := NewTaskStore()
	started := make(chan struct{}, taskCount)
	release := make(chan struct{})
	releaseAll := sync.OnceFunc(func() { close(release) })
	pool, err := newWorkerPool(store, workerCount, queueCapacity, DefaultTaskTimeout, func(ctx context.Context, matches []Match) (Report, error) {
		started <- struct{}{}
		<-release
		return analyzeMatches(ctx, matches)
	})
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Stop()
	defer releaseAll()

	waitForStart := func() {
		t.Helper()
		select {
		case <-started:
		case <-time.After(2 * time.Second):
			t.Fatal("воркер не начал обработку")
		}
	}
	submit := func(id int) {
		t.Helper()
		if err := pool.Submit(id); err != nil {
			t.Fatalf("Submit(%d): %v", id, err)
		}
	}
	checkStatus := func(id int, want string) Task {
		t.Helper()
		task, err := store.Get(id)
		if err != nil {
			t.Fatal(err)
		}
		if task.Status != want {
			t.Fatalf("Task %d: статус %s, ожидался %s", id, task.Status, want)
		}
		return task
	}

	ids := make([]int, taskCount)
	for i := range ids {
		task, err := store.Create([]Match{{Result: ResultWin, Kills: (i + 1) * 10}})
		if err != nil {
			t.Fatal(err)
		}
		ids[i] = task.ID
	}

	// Оба воркера остаются заняты, пока демо не пошлёт сигнал в release.
	for _, id := range ids[:workerCount] {
		submit(id)
		waitForStart()
		checkStatus(id, StatusProcessing)
	}
	t.Logf("Два воркера заняты: задачи %v в processing", ids[:workerCount])
	if err := pool.Submit(ids[0]); err == nil {
		t.Fatal("повторная отправка задачи в processing прошла")
	}
	t.Logf("Повторная отправка задачи %d отклонена", ids[0])

	waiting := ids[workerCount : taskCount-1]
	for _, id := range waiting {
		submit(id)
		checkStatus(id, StatusQueued)
	}
	t.Logf("Очередь заполнена: задачи %v в queued", waiting)

	last := ids[taskCount-1]
	if err := pool.Submit(last); !errors.Is(err, ErrQueueFull) {
		t.Fatalf("Submit(%d): получено %v, ожидался ErrQueueFull", last, err)
	}
	checkStatus(last, StatusPending)
	t.Logf("Задача %d отклонена с ErrQueueFull и осталась в pending", last)

	// Даём одному воркеру закончить задачу и забрать следующую из очереди.
	select {
	case release <- struct{}{}:
	case <-time.After(2 * time.Second):
		t.Fatal("воркер не дождался разрешения на обработку")
	}
	waitForStart()
	checkStatus(waiting[0], StatusProcessing)
	submit(last)
	checkStatus(last, StatusQueued)
	t.Logf("Воркер забрал задачу %d. Задача %d принята при повторной отправке", waiting[0], last)

	t.Log("Освобождаем воркеров и вызываем Stop")
	releaseAll()
	pool.Stop()
	for i, id := range ids {
		task := checkStatus(id, StatusCompleted)
		wantKills := (i + 1) * 10
		if task.Result.MatchCount != 1 || task.Result.Wins != 1 || task.Result.TotalKills != wantKills {
			t.Fatalf("Task %d: неверный отчёт %+v", id, task.Result)
		}
		t.Logf("Task %d: %s, убийства: %d", id, task.Status, task.Result.TotalKills)
	}

	extra, err := store.Create([]Match{{Result: ResultDraw}})
	if err != nil {
		t.Fatal(err)
	}
	if err := pool.Submit(extra.ID); !errors.Is(err, ErrPoolStopped) {
		t.Fatalf("Submit(%d): получено %v, ожидался ErrPoolStopped", extra.ID, err)
	}
	checkStatus(extra.ID, StatusPending)
	t.Logf("Пул остановлен, новая задача %d отклонена с ErrPoolStopped", extra.ID)
}

func TestWorkerPoolRejectsDuplicateAndPostStopSubmissions(t *testing.T) {
	store := NewTaskStore()
	task, err := store.Create(sampleMatches())
	if err != nil {
		t.Fatal(err)
	}
	pool, err := NewWorkerPool(store, 2, 3)
	if err != nil {
		t.Fatal(err)
	}
	if err := pool.Submit(task.ID); err != nil {
		t.Fatal(err)
	}
	if err := pool.Submit(task.ID); err == nil {
		t.Fatal("duplicate submission accepted")
	}
	pool.Stop()
	pool.Stop()
	if err := pool.Submit(task.ID); !errors.Is(err, ErrPoolStopped) {
		t.Fatalf("got %v, want stopped error", err)
	}
	processed, err := store.Get(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if processed.Status != StatusCompleted {
		t.Fatalf("accepted task was not drained: %+v", processed)
	}
}

func TestTaskStoreConcurrentAccess(t *testing.T) {
	store := NewTaskStore()
	var wg sync.WaitGroup
	for worker := 0; worker < 8; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				task, err := store.Create(sampleMatches())
				if err != nil {
					t.Error(err)
					return
				}
				if _, err := store.Get(task.ID); err != nil {
					t.Error(err)
					return
				}
			}
		}()
	}
	wg.Wait()
}

func TestConcurrentSubmitAndStop(t *testing.T) {
	store := NewTaskStore()
	pool, err := NewWorkerPool(store, 2, 3)
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]int, 40)
	for i := range ids {
		task, e := store.Create(sampleMatches())
		if e != nil {
			t.Fatal(e)
		}
		ids[i] = task.ID
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	accepted := make([]int, 0, len(ids))
	for _, id := range ids {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			if err := pool.Submit(id); err == nil {
				mu.Lock()
				accepted = append(accepted, id)
				mu.Unlock()
			}
		}(id)
	}
	go pool.Stop()
	wg.Wait()
	pool.Stop()
	for _, id := range accepted {
		task, e := store.Get(id)
		if e != nil {
			t.Fatal(e)
		}
		if task.Status != StatusCompleted {
			t.Fatalf("accepted task %d ended in %s", id, task.Status)
		}
	}
}
