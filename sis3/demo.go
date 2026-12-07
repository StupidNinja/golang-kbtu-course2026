package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"sync"
)

func runWorkerDemo(paths []string, out io.Writer) error {
	const workerCount = DefaultWorkerCount
	const queueCapacity = DefaultQueueCapacity
	const taskCount = workerCount + queueCapacity + 1
	if len(paths) != taskCount {
		return fmt.Errorf("для демо нужно %d JSON-файлов, передано %d", taskCount, len(paths))
	}

	store := NewTaskStore()
	ids := make([]int, 0, taskCount)
	for _, path := range paths {
		matches, err := readSessionFile(path)
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		task, err := store.Create(matches)
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		ids = append(ids, task.ID)
	}

	started := make(chan struct{}, taskCount)
	release := make(chan struct{})
	releaseAll := sync.OnceFunc(func() { close(release) })
	pool, err := newWorkerPool(store, workerCount, queueCapacity, DefaultTaskTimeout, func(ctx context.Context, matches []Match) (Report, error) {
		started <- struct{}{}
		// Пауза только для демо, чтобы заполнение очереди было видно при каждом запуске.
		<-release
		return analyzeMatches(ctx, matches)
	})
	if err != nil {
		return err
	}
	defer pool.Stop()
	defer releaseAll()

	log := bufio.NewWriter(out)
	fmt.Fprintf(log, "Пул: %d воркера, мест в очереди: %d\n", workerCount, queueCapacity)
	for _, id := range ids[:workerCount] {
		if err := pool.Submit(id); err != nil {
			return err
		}
		<-started
	}
	fmt.Fprintf(log, "Воркеры заняты: %v в processing\n", ids[:workerCount])
	if err := pool.Submit(ids[0]); err == nil {
		return fmt.Errorf("Task %d: повторная отправка прошла", ids[0])
	}
	fmt.Fprintf(log, "Task %d: повторная отправка отклонена\n", ids[0])

	waiting := ids[workerCount : taskCount-1]
	for _, id := range waiting {
		if err := pool.Submit(id); err != nil {
			return err
		}
	}
	fmt.Fprintf(log, "Очередь заполнена: %v в queued\n", waiting)

	last := ids[taskCount-1]
	if err := pool.Submit(last); !errors.Is(err, ErrQueueFull) {
		return fmt.Errorf("Task %d: ожидался ErrQueueFull, получено %v", last, err)
	}
	fmt.Fprintf(log, "Task %d: ErrQueueFull, статус pending\n", last)

	// Один воркер завершает расчёт и забирает следующую задачу, освобождая место.
	release <- struct{}{}
	<-started
	if err := pool.Submit(last); err != nil {
		return err
	}
	fmt.Fprintf(log, "Task %d: принята при повторной отправке\n", last)

	releaseAll()
	pool.Stop()
	fmt.Fprintln(log, "Stop: воркеры завершили обработку")
	for i, id := range ids {
		task, err := store.Get(id)
		if err != nil {
			return err
		}
		if task.Status != StatusCompleted {
			return fmt.Errorf("%s: task %d ended in state %s", paths[i], id, task.Status)
		}
		fmt.Fprintf(log, "Task %d (%s) | Status: %s | Matches: %d | Total kills: %d | Win rate: %.2f%%\n",
			id, filepath.Base(paths[i]), task.Status, task.Result.MatchCount, task.Result.TotalKills, task.Result.WinRate)
	}
	extra, err := store.Create([]Match{{Result: ResultDraw}})
	if err != nil {
		return err
	}
	if err := pool.Submit(extra.ID); !errors.Is(err, ErrPoolStopped) {
		return fmt.Errorf("после Stop ожидался ErrPoolStopped, получено %v", err)
	}
	fmt.Fprintf(log, "Task %d: отправка после Stop отклонена с ErrPoolStopped\n", extra.ID)
	return log.Flush()
}
