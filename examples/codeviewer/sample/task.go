package main

import (
	"errors"
	"fmt"
	"strings"
)

// TaskStatus is the lifecycle state of a task.
type TaskStatus string

const (
	StatusPending TaskStatus = "pending"
	StatusDone    TaskStatus = "done"
)

// Task is one item on the mini taskboard.
type Task struct {
	ID     string
	Title  string
	Status TaskStatus
}

// Validate rejects tasks without an ID or title and normalizes the title.
func (t *Task) Validate() error {
	t.ID = strings.TrimSpace(t.ID)
	t.Title = strings.TrimSpace(t.Title)
	if t.ID == "" {
		return errors.New("task id is required")
	}
	if t.Title == "" {
		return errors.New("task title is required")
	}
	if t.Status == "" {
		t.Status = StatusPending
	}
	if t.Status != StatusPending && t.Status != StatusDone {
		return fmt.Errorf("unknown task status %q", t.Status)
	}
	return nil
}
