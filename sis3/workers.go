package main

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

const (
	DefaultWorkerCount   = 2
	DefaultQueueCapacity = 3
	DefaultTaskTimeout   = 2 * time.Second
)

var (
	ErrQueueFull   = errors.New("task queue is full")
	ErrPoolStopped = errors.New("worker pool is stopped")
)

type WorkerPool struct {
	store   *TaskStore
	queue   chan int
	mu      sync.Mutex
	stopped bool
	done    chan struct{}
	cancel  context.CancelFunc
}

func NewWorkerPool(store *TaskStore, workerCount, queueCapacity int) (*WorkerPool, error) {
	return newWorkerPool(store, workerCount, queueCapacity, DefaultTaskTimeout, analyzeMatches)
}

func newWorkerPool(store *TaskStore, workerCount, queueCapacity int, taskTimeout time.Duration, process func(context.Context, []Match) (Report, error)) (*WorkerPool, error) {
	if store == nil {
		return nil, errors.New("task store is required")
	}
	if workerCount < 2 {
		return nil, errors.New("worker pool must have at least 2 workers")
	}
	if queueCapacity < 1 {
		return nil, errors.New("queue capacity must be positive")
	}
	if taskTimeout <= 0 {
		return nil, errors.New("task timeout must be positive")
	}
	if process == nil {
		return nil, errors.New("processor is required")
	}

	ctx, cancel := context.WithCancel(context.Background())
	pool := &WorkerPool{
		store:  store,
		queue:  make(chan int, queueCapacity),
		done:   make(chan struct{}),
		cancel: cancel,
	}
	var workers sync.WaitGroup
	for i := 0; i < workerCount; i++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			pool.worker(ctx, taskTimeout, process)
		}()
	}
	go func() {
		workers.Wait()
		cancel()
		close(pool.done)
	}()
	return pool, nil
}

func (p *WorkerPool) Submit(id int) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stopped {
		return ErrPoolStopped
	}
	if err := p.store.markQueued(id); err != nil {
		return err
	}
	select {
	case p.queue <- id:
		return nil
	default:
		p.store.returnToPending(id)
		return ErrQueueFull
	}
}

// submitSession accepts already validated input from an HTTP request.
func (p *WorkerPool) submitSession(ctx context.Context, matches []Match) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stopped {
		return 0, ErrPoolStopped
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	// Only the submitters can fill the queue and they all hold this mutex.
	if len(p.queue) == cap(p.queue) {
		return 0, ErrQueueFull
	}
	task := p.store.create(matches, StatusQueued)
	p.queue <- task.ID
	return task.ID, nil
}

func (p *WorkerPool) beginStop() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.stopped {
		p.stopped = true
		close(p.queue)
	}
}

func (p *WorkerPool) Stop() {
	p.beginStop()
	<-p.done
}

func (p *WorkerPool) worker(ctx context.Context, timeout time.Duration, process func(context.Context, []Match) (Report, error)) {
	for id := range p.queue {
		task, err := p.store.startQueued(id)
		if err != nil {
			continue
		}

		taskContext, cancel := context.WithTimeout(ctx, timeout)
		var report Report
		processErr := taskContext.Err()
		if processErr == nil {
			report, processErr = process(taskContext, task.Input)
		}
		if err := taskContext.Err(); err != nil {
			processErr = err
		}
		cancel()
		p.store.finishProcessing(id, report, processErr)
	}
}

func (s *TaskStore) startQueued(id int) (Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	task, ok := s.tasks[id]
	if !ok {
		return Task{}, fmt.Errorf("task %d not found", id)
	}
	if task.Status != StatusQueued {
		return Task{}, fmt.Errorf("task %d is in state %s", id, task.Status)
	}
	task.Status = StatusProcessing
	s.tasks[id] = task
	return copyTask(task), nil
}

func (s *TaskStore) finishProcessing(id int, report Report, processErr error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	task, ok := s.tasks[id]
	if !ok || task.Status != StatusProcessing {
		return
	}
	if processErr != nil {
		task.Status = StatusFailed
		task.Error = processErr.Error()
		task.Result = Report{}
	} else {
		task.Status = StatusCompleted
		task.Result = report
	}
	s.tasks[id] = task
}
