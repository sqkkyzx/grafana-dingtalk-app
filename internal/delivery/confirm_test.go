package delivery

import (
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestConcurrentConfirmQueuesLatestResolvedUpdate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "queue.sqlite")
	store := openTestStore(t, path, nil)
	other := openTestStore(t, path, nil)
	first := testEvent("incident", firing, "firing")
	last := testEvent("incident", resolved, "resolved")
	enqueueTestEvents(t, store, first)
	checkSend(t, store, first, true, ErrCardAlreadyExists)
	enqueueTestEvents(t, store, last)
	if record := recordsByID(t, store)[first.ID]; !record.CanConfirm || record.Status != resolved {
		t.Fatalf("expected a confirmable failed create with a pending resolution: %+v", record)
	}
	checkEmptyQueue(t, store)

	const confirmations = 8
	var workers sync.WaitGroup
	start := make(chan struct{})
	results := make(chan error, confirmations)
	for i := range confirmations {
		confirmingStore := store
		if i%2 == 1 {
			confirmingStore = other
		}
		workers.Go(func() {
			<-start
			results <- confirmingStore.Confirm(t.Context(), first.ID)
		})
	}
	close(start)
	workers.Wait()
	close(results)
	successes := 0
	for err := range results {
		if err == nil {
			successes++
		} else if !errors.Is(err, ErrNotFailed) {
			t.Error(err)
		}
	}
	if successes != 1 {
		t.Fatalf("%d concurrent confirmations succeeded, want 1", successes)
	}
	if record := recordsByID(t, store)[first.ID]; record.CanConfirm || record.Delivery != queued ||
		record.Attempts != 0 || record.Error != "" || record.Status != resolved {
		t.Fatalf("unexpected confirmed record: %+v", record)
	}
	checkSend(t, other, last, false, nil)
	checkEmptyQueue(t, store)
	if err := store.Confirm(t.Context(), first.ID); !errors.Is(err, ErrNotFailed) {
		t.Fatalf("stale Confirm = %v, want ErrNotFailed", err)
	}
}

func TestConfirmUnknownCreateAfterRetriesExhausted(t *testing.T) {
	now := time.Now()
	store := openTestStore(t, filepath.Join(t.TempDir(), "queue.sqlite"), func() time.Time { return now })
	event := testEvent("incident", firing, "firing")
	enqueueTestEvents(t, store, event)
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		checkSend(t, store, event, true, ErrOutcomeUnknown)
		if attempt < maxAttempts {
			if record := recordsByID(t, store)[event.ID]; record.CanConfirm {
				t.Fatalf("retrying create can be confirmed: %+v", record)
			}
			if err := store.Confirm(t.Context(), event.ID); !errors.Is(err, ErrNotFailed) {
				t.Fatalf("Confirm during backoff = %v, want ErrNotFailed", err)
			}
		}
		now = now.Add(time.Minute)
	}
	if record := recordsByID(t, store)[event.ID]; !record.CanConfirm || record.Delivery != failed {
		t.Fatalf("exhausted create should be confirmable: %+v", record)
	}
	if err := store.Confirm(t.Context(), event.ID); err != nil {
		t.Fatal(err)
	}
	checkSend(t, store, event, false, nil)
}

func TestConfirmRejectsDeliveryWithInvalidOrStaleState(t *testing.T) {
	store := openTestStore(t, filepath.Join(t.TempDir(), "queue.sqlite"), nil)
	changed := testEvent("changed", firing, "changed")
	update := testEvent("update", firing, "initial")
	stale := testEvent("stale", firing, "stale")
	noPending := testEvent("no-pending", firing, "no pending")
	emptyPending := testEvent("empty-pending", firing, "empty pending")
	enqueueTestEvents(t, store, changed)
	checkSend(t, store, changed, true, ErrTargetChanged)
	enqueueTestEvents(t, store, update)
	checkSend(t, store, update, true, nil)
	update.Title = "updated"
	enqueueTestEvents(t, store, update)
	checkSend(t, store, update, false, ErrCardAlreadyExists)
	enqueueTestEvents(t, store, stale)
	checkSend(t, store, stale, true, ErrCardAlreadyExists)
	if record := recordsByID(t, store)[stale.ID]; !record.CanConfirm {
		t.Fatalf("original failed record should be confirmable: %+v", record)
	}
	if err := store.Retry(t.Context(), stale.ID); err != nil {
		t.Fatal(err)
	}
	// Reproduce an older queue record with the failure flag but no payload.
	enqueueTestEvents(t, store, noPending, emptyPending)
	if _, err := store.db.Exec(`UPDATE deliveries SET delivery = 'failed', last_failure = ? WHERE id = ?`,
		ErrCardAlreadyExists, noPending.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`UPDATE deliveries SET delivery = 'failed', last_failure = ?, pending_event = x'' WHERE id = ?`,
		ErrCardAlreadyExists, emptyPending.ID); err != nil {
		t.Fatal(err)
	}
	enqueueTestEvents(t, store, testEvent("skipped", resolved, "skipped"))

	records := recordsByID(t, store)
	for _, id := range []string{"changed", "update", "stale", "no-pending", "empty-pending", "skipped", "missing"} {
		if records[id].CanConfirm {
			t.Errorf("record %q shows confirmation action: %+v", id, records[id])
		}
		if err := store.Confirm(t.Context(), id); !errors.Is(err, ErrNotFailed) {
			t.Errorf("Confirm(%q) = %v, want ErrNotFailed", id, err)
		}
	}
	checkSend(t, store, stale, true, nil)
	checkEmptyQueue(t, store)
}
