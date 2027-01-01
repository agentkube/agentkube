package utils

import (
	"errors"
	"sort"
	"testing"
	"time"
)

// processor runs a function for every operation it is given.
type processor func(op *Operation) error

func (p processor) ProcessOperation(op *Operation) error { return p(op) }
func (p processor) CanProcess(string) bool               { return true }

// idleQueue has no workers, so a test decides when each operation runs.
func idleQueue(room int) *Queue {
	return &Queue{
		operations: map[string]*Operation{},
		workChan:   make(chan string, room),
		stopChan:   make(chan bool),
		processors: map[string]OperationProcessor{},
	}
}

func mustGet(t *testing.T, q *Queue, id string) *Operation {
	t.Helper()

	op, found := q.GetOperation(id)
	if !found {
		t.Fatalf("operation %s is not in the queue", id)
	}

	return op
}

func TestOperationRunsInTheBackgroundAndReportsSuccess(t *testing.T) {
	q := NewQueue(QueueConfig{Workers: 2})
	defer q.Stop()

	targets := make(chan string, 1)
	q.RegisterProcessor("install", processor(func(op *Operation) error {
		targets <- op.Target
		return nil
	}))
	id := q.AddOperation("install", "prod", "system", nil, nil).ID

	if got := <-targets; got != "prod" {
		t.Errorf("target = %q, want prod", got)
	}

	deadline := time.Now().Add(5 * time.Second)
	for mustGet(t, q, id).Status != StatusCompleted {
		if time.Now().After(deadline) {
			t.Fatalf("operation = %+v, want it completed", mustGet(t, q, id))
		}
		time.Sleep(time.Millisecond)
	}

	op := mustGet(t, q, id)
	if op.Progress != 100 || op.EndTime == nil || op.Error != "" {
		t.Errorf("operation = %+v, want 100%%, an end time and no error", op)
	}
}

func TestOperationIsTriedAgainAfterAFailure(t *testing.T) {
	q := idleQueue(1)
	q.RegisterProcessor("install", processor(func(*Operation) error { return errors.New("no connection") }))
	id := q.AddOperation("install", "prod", "system", nil, nil).ID

	q.processOperation(<-q.workChan)

	op := mustGet(t, q, id)
	if op.Status != StatusPending || op.RetryCount != 1 || op.EndTime != nil {
		t.Errorf("operation = %+v, want it waiting for a second try", op)
	}
	if op.Error != "no connection" {
		t.Errorf("error = %q, want the reason for the failure", op.Error)
	}
}

func TestOperationFailsAfterItsLastTry(t *testing.T) {
	q := idleQueue(1)
	q.RegisterProcessor("install", processor(func(*Operation) error { return errors.New("no connection") }))
	id := q.AddOperation("install", "prod", "system", nil, nil).ID
	q.operations[id].RetryCount = q.operations[id].MaxRetries - 1

	q.processOperation(<-q.workChan)

	op := mustGet(t, q, id)
	if op.Status != StatusFailed || op.EndTime == nil || op.Error != "no connection" {
		t.Errorf("operation = %+v, want it failed with a reason", op)
	}
}

func TestOperationNobodyCanRunFails(t *testing.T) {
	q := idleQueue(1)
	id := q.AddOperation("unknown", "prod", "system", nil, nil).ID

	q.processOperation(<-q.workChan)

	if op := mustGet(t, q, id); op.Status != StatusFailed || op.Message == "" {
		t.Errorf("operation = %+v, want it failed with a message", op)
	}
}

func TestOperationIsRefusedWhenTheQueueIsFull(t *testing.T) {
	q := idleQueue(1)
	q.AddOperation("install", "one", "system", nil, nil)
	id := q.AddOperation("install", "two", "system", nil, nil).ID

	if op := mustGet(t, q, id); op.Status != StatusFailed || op.Error == "" {
		t.Errorf("operation = %+v, want it failed rather than waiting for ever", op)
	}
}

func TestCancellingAWaitingOperationStopsItRunning(t *testing.T) {
	q := idleQueue(1)
	ran := false
	q.RegisterProcessor("install", processor(func(*Operation) error { ran = true; return nil }))
	id := q.AddOperation("install", "prod", "system", nil, nil).ID

	if !q.CancelOperation(id) {
		t.Fatal("a waiting operation could not be cancelled")
	}
	q.processOperation(<-q.workChan)

	if ran {
		t.Error("the cancelled operation still ran")
	}
	if got := mustGet(t, q, id).Status; got != StatusCancelled {
		t.Errorf("status = %q, want cancelled", got)
	}
}

func TestOnlyWaitingOperationsCanBeCancelled(t *testing.T) {
	q := idleQueue(1)
	id := q.AddOperation("install", "prod", "system", nil, nil).ID

	for _, status := range []OperationStatus{StatusRunning, StatusCompleted, StatusFailed} {
		q.UpdateOperation(id, status, 50, "", nil)
		if q.CancelOperation(id) {
			t.Errorf("an operation that is %s was reported as cancelled", status)
		}
	}
	if q.CancelOperation("missing") {
		t.Error("an operation that is not there was reported as cancelled")
	}
}

func TestOperationsCanBeFiltered(t *testing.T) {
	q := idleQueue(5)
	q.AddOperation("install", "prod", "dan", nil, []string{"metrics"})
	q.AddOperation("install", "staging", "system", nil, []string{"metrics", "slow"})
	failed := q.AddOperation("remove", "prod", "system", nil, nil)
	q.UpdateOperation(failed.ID, StatusFailed, 0, "", errors.New("refused"))

	tests := map[string]struct {
		filters map[string]string
		want    []string
	}{
		"everything":      {nil, []string{"install prod", "install staging", "remove prod"}},
		"by target":       {map[string]string{"target": "prod"}, []string{"install prod", "remove prod"}},
		"by status":       {map[string]string{"status": "failed"}, []string{"remove prod"}},
		"by tag":          {map[string]string{"tag": "slow"}, []string{"install staging"}},
		"by person":       {map[string]string{"createdBy": "dan"}, []string{"install prod"}},
		"two at once":     {map[string]string{"type": "install", "target": "prod"}, []string{"install prod"}},
		"nothing matches": {map[string]string{"target": "dev"}, nil},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			var got []string
			for _, op := range q.ListOperations(test.filters) {
				got = append(got, op.Type+" "+op.Target)
			}
			sort.Strings(got)
			if len(got) != len(test.want) {
				t.Fatalf("found %v, want %v", got, test.want)
			}
			for i := range got {
				if got[i] != test.want[i] {
					t.Errorf("found %v, want %v", got, test.want)
				}
			}
		})
	}

	stats := q.GetQueueStats()
	if stats["total"] != 3 || stats["pending"] != 2 || stats["failed"] != 1 {
		t.Errorf("stats = %v, want 3 in all, 2 waiting and 1 failed", stats)
	}
}

func TestReadingAnOperationCannotChangeTheQueue(t *testing.T) {
	q := idleQueue(1)
	id := q.AddOperation("install", "prod", "system", map[string]any{"size": "small"}, []string{"metrics"}).ID

	op := mustGet(t, q, id)
	op.Status, op.Data["size"], op.Tags[0] = StatusFailed, "large", "changed"

	if got := mustGet(t, q, id); got.Status != StatusPending || got.Data["size"] != "small" || got.Tags[0] != "metrics" {
		t.Errorf("operation = %+v, want it unchanged", got)
	}
}

func TestOldFinishedOperationsAreForgotten(t *testing.T) {
	q := idleQueue(4)
	add := func(target string, status OperationStatus, age time.Duration) {
		op := q.AddOperation("install", target, "system", nil, nil)
		q.UpdateOperation(op.ID, status, 0, "", nil)
		q.operations[op.ID].StartTime = time.Now().Add(-age)
	}
	add("old and done", StatusCompleted, 2*time.Hour)
	add("old and failed", StatusFailed, 2*time.Hour)
	add("old and running", StatusRunning, 2*time.Hour)
	add("recent", StatusCompleted, 30*time.Minute)

	q.cleanupOldOperations()

	for target, want := range map[string]int{
		"old and done": 0, "old and failed": 0, "old and running": 1, "recent": 1,
	} {
		if got := len(q.GetOperationsByTarget(target)); got != want {
			t.Errorf("%q: %d left, want %d", target, got, want)
		}
	}
}
