package main

import (
	"errors"
	"sort"
	"sync"
)

// Store is a concurrency-safe in-memory task store.
type Store struct {
	mu    sync.Mutex
	tasks map[string]*Task
}

// NewStore creates an empty store.
func NewStore() *Store {
	return &Store{tasks: make(map[string]*Task)}
}

// Add validates and stores a copy of the task.
func (s *Store) Add(task Task) error {
	if err := task.Validate(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.tasks[task.ID]; exists {
		return errors.New("task already exists: " + task.ID)
	}
	cp := task
	s.tasks[task.ID] = &cp
	return nil
}

// Complete marks a known task as done.
func (s *Store) Complete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	task, ok := s.tasks[id]
	if !ok {
		return errors.New("unknown task: " + id)
	}
	task.Status = StatusDone
	return nil
}

// Pending returns copies of all pending tasks sorted by ID.
func (s *Store) Pending() []Task {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Task, 0, len(s.tasks))
	for _, task := range s.tasks {
		if task.Status == StatusPending {
			out = append(out, *task)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// SeedDemo adds the sample tasks used by main.
func SeedDemo(s *Store) error {
	for _, task := range []Task{
		{ID: "T-001", Title: "Write the viewer demo"},
		{ID: "T-002", Title: "Review HITL approval flow"},
		{ID: "T-003", Title: "Summarize this sample"},
	} {
		if err := s.Add(task); err != nil {
			return err
		}
	}
	return nil
}
