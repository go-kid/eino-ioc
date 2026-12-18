# Mini Taskboard

A tiny Go sample used as the target repository for the codeviewer HITL demo.

## Layout

- `task.go` — `Task` value type, status constants (`pending`, `done`) and validation.
- `store.go` — in-memory `Store`: add, complete, list pending, snapshot.
- `main.go` — wires a `Store`, seeds three sample tasks, prints the pending list,
  completes one task and prints the remaining pending list.

## Flow

1. `main` calls `NewStore`.
2. `SeedDemo` adds sample tasks through `Store.Add`.
3. `Store.Pending` returns a copy sorted by task ID.
4. `Store.Complete` marks a task done; completing an unknown ID is an error.

## Known limitations

- Storage is process memory only; there is no persistence.
- No HTTP/CLI flags yet; the seed data is hard-coded in `main.go`.
- Concurrent access is protected by a mutex, but there are no tests in this sample.
