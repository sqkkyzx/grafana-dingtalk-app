package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func openTestStore(t *testing.T, path string, now func() time.Time) *Store {
	t.Helper()
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if now != nil {
		store.now = now
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	return store
}

func enqueueTestEvents(t *testing.T, store *Store, events ...Event) {
	t.Helper()
	if err := store.Enqueue(t.Context(), events); err != nil {
		t.Fatal(err)
	}
}

func testEvent(id, status, title string) Event {
	return Event{ID: id, Channel: "alerts", GroupID: "private-group", ClientID: "client", TemplateID: "template",
		Status: status, Title: title, Fields: map[string]string{"message": "private message"}}
}

func checkSend(t *testing.T, store *Store, want Event, wantCreate bool, sendErr error) {
	t.Helper()
	processed, err := store.ProcessOne(t.Context(), func(_ context.Context, create bool, event Event) error {
		if create != wantCreate || event.ID != want.ID || event.Status != want.Status || event.Title != want.Title {
			t.Errorf("send (create=%t, id=%q, status=%q, title=%q), want (%t, %q, %q, %q)",
				create, event.ID, event.Status, event.Title, wantCreate, want.ID, want.Status, want.Title)
		}
		if event.Fields["message"] != want.Fields["message"] || event.GroupID != want.GroupID ||
			event.ClientID != want.ClientID || event.TemplateID != want.TemplateID {
			t.Error("send did not preserve the card contents and destination")
		}
		return sendErr
	})
	if err != nil || !processed {
		t.Fatalf("ProcessOne = %t, %v; want true, nil", processed, err)
	}
}

func checkEmptyQueue(t *testing.T, store *Store) {
	t.Helper()
	processed, err := store.ProcessOne(t.Context(), func(context.Context, bool, Event) error {
		t.Error("unexpected delivery")
		return nil
	})
	if err != nil || processed {
		t.Fatalf("ProcessOne = %t, %v; want false, nil", processed, err)
	}
}

func recordsByID(t *testing.T, store *Store) map[string]Record {
	t.Helper()
	records, err := store.List(t.Context(), 100)
	if err != nil {
		t.Fatal(err)
	}
	byID := make(map[string]Record, len(records))
	for _, record := range records {
		byID[record.ID] = record
	}
	return byID
}

func TestQueueSurvivesReopenAndRetriesCreateBeforeResolve(t *testing.T) {
	now := time.Now()
	clock := func() time.Time { return now }
	path := filepath.Join(t.TempDir(), "queue ? test.sqlite")
	store := openTestStore(t, path, clock)
	first := testEvent("incident", firing, "initial")
	last := testEvent("incident", resolved, "resolved")
	enqueueTestEvents(t, store, first)
	checkSend(t, store, first, true, errors.New("upstream error containing a secret"))
	enqueueTestEvents(t, store, last)
	checkEmptyQueue(t, store)

	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store = openTestStore(t, path, clock)
	record := recordsByID(t, store)[first.ID]
	if record.Status != resolved || record.Delivery != retrying || record.Attempts != 1 || record.Error != failureOther.Error() {
		t.Fatalf("unexpected persisted record: %+v", record)
	}
	recordJSON, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"private", "secret", "fields", "ClientID", "GroupID"} {
		if strings.Contains(string(recordJSON), secret) {
			t.Errorf("visible record exposes %q", secret)
		}
	}
	checkEmptyQueue(t, store)
	now = now.Add(5 * time.Second)
	checkSend(t, store, first, true, nil)
	checkSend(t, store, last, false, nil)
	checkEmptyQueue(t, store)
	count, err := store.CountCreatedSince(t.Context(), now)
	if err != nil || count != 1 {
		t.Fatalf("CountCreatedSince = %d, %v; want 1, nil", count, err)
	}
	count, err = store.CountCreatedSince(t.Context(), now.Add(time.Nanosecond))
	if err != nil || count != 0 {
		t.Fatalf("CountCreatedSince after create = %d, %v; want 0, nil", count, err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Errorf("database permissions = %o, want 600", info.Mode().Perm())
	}
}

func TestCoalesceRepeatsAndIgnoreLateFiring(t *testing.T) {
	store := openTestStore(t, filepath.Join(t.TempDir(), "queue.sqlite"), nil)
	initial := testEvent("incident", firing, "initial")
	current := testEvent("incident", firing, "current")
	enqueueTestEvents(t, store, initial, initial, current)
	repeat := testEvent("incident", firing, "repeat to ignore")
	repeat.IgnoreRepeat = true
	enqueueTestEvents(t, store, repeat)
	checkSend(t, store, current, true, nil)
	enqueueTestEvents(t, store, repeat, current)
	checkEmptyQueue(t, store)
	update := testEvent("incident", firing, "updated")
	enqueueTestEvents(t, store, update)
	checkSend(t, store, update, false, nil)
	restore := testEvent("incident", resolved, "resolved")
	restore.IgnoreRepeat = true
	enqueueTestEvents(t, store, restore, update, restore)
	checkSend(t, store, restore, false, nil)
	checkEmptyQueue(t, store)
	if record := recordsByID(t, store)[initial.ID]; record.Status != resolved || record.Delivery != sent {
		t.Fatalf("unexpected final record: %+v", record)
	}
}

func TestSkipResolutionBeforeAnyCreate(t *testing.T) {
	store := openTestStore(t, filepath.Join(t.TempDir(), "queue.sqlite"), nil)
	enqueueTestEvents(t, store,
		testEvent("orphan", resolved, "resolved"),
		testEvent("orphan", firing, "late firing"),
		testEvent("coalesced", firing, "firing"),
		testEvent("coalesced", resolved, "resolved"),
	)
	checkEmptyQueue(t, store)
	records := recordsByID(t, store)
	if len(records) != 2 {
		t.Fatalf("got %d records, want 2", len(records))
	}
	for _, record := range records {
		if record.Status != resolved || record.Delivery != skipped || record.Attempts != 0 {
			t.Errorf("unexpected skip record: %+v", record)
		}
	}
}

func TestFailuresBackOffAndCanBeRetriedManually(t *testing.T) {
	now := time.Now()
	store := openTestStore(t, filepath.Join(t.TempDir(), "queue.sqlite"), func() time.Time { return now })
	event := testEvent("incident", firing, "initial")
	enqueueTestEvents(t, store, event)
	if err := store.Retry(t.Context(), event.ID); !errors.Is(err, ErrNotFailed) {
		t.Errorf("Retry queued record = %v, want ErrNotFailed", err)
	}
	if err := store.Retry(t.Context(), "missing"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Retry missing record = %v, want ErrNotFound", err)
	}
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		checkSend(t, store, event, true, errors.New("unavailable"))
		wantDelivery := retrying
		if attempt == maxAttempts {
			wantDelivery = failed
		}
		record := recordsByID(t, store)[event.ID]
		if record.Attempts != attempt || record.Delivery != wantDelivery || record.Error == "" {
			t.Errorf("attempt %d produced %+v", attempt, record)
		}
		now = now.Add(5*time.Second*(1<<(attempt-1)) - time.Nanosecond)
		checkEmptyQueue(t, store)
		now = now.Add(time.Nanosecond)
	}
	enqueueTestEvents(t, store, event)
	checkEmptyQueue(t, store)
	if err := store.Retry(t.Context(), event.ID); err != nil {
		t.Fatal(err)
	}
	checkSend(t, store, event, true, nil)
	if record := recordsByID(t, store)[event.ID]; record.Attempts != 1 || record.Delivery != sent || record.Error != "" {
		t.Errorf("unexpected record after manual retry: %+v", record)
	}
}

func TestConcurrentWritesAndClaimsWhileSending(t *testing.T) {
	path := filepath.Join(t.TempDir(), "queue.sqlite")
	firstStore := openTestStore(t, path, nil)
	secondStore := openTestStore(t, path, nil)
	first := testEvent("incident", firing, "initial")
	last := testEvent("incident", resolved, "resolved")
	enqueueTestEvents(t, firstStore, first)

	started := make(chan struct{})
	release := make(chan struct{})
	defer close(release)
	completed := make(chan error, 1)
	go func() {
		processed, err := firstStore.ProcessOne(t.Context(), func(ctx context.Context, create bool, event Event) error {
			if !create || event.ID != first.ID {
				t.Error("unexpected claimed event")
			}
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
				return ctx.Err()
			}
			return nil
		})
		if !processed && err == nil {
			err = errors.New("first store did not process")
		}
		completed <- err
	}()
	select {
	case <-started:
	case err := <-completed:
		t.Fatalf("worker finished before sending: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("worker did not start")
	}
	enqueueTestEvents(t, secondStore, last)
	checkEmptyQueue(t, secondStore)

	var writers sync.WaitGroup
	for range 12 {
		writers.Go(func() {
			if err := secondStore.Enqueue(t.Context(), []Event{first}); err != nil {
				t.Error(err)
			}
		})
	}
	writers.Wait()
	release <- struct{}{}
	if err := <-completed; err != nil {
		t.Fatal(err)
	}
	checkSend(t, secondStore, last, false, nil)
	checkEmptyQueue(t, firstStore)
}

func TestExpiredCreateLeaseReplaysOriginalPayload(t *testing.T) {
	now := time.Now()
	clock := func() time.Time { return now }
	path := filepath.Join(t.TempDir(), "queue.sqlite")
	store := openTestStore(t, path, clock)
	original := testEvent("incident", firing, "original")
	latest := testEvent("incident", firing, "newest")
	enqueueTestEvents(t, store, original)
	claim, err := store.claim(t.Context())
	if err != nil || claim == nil || !claim.create {
		t.Fatalf("first claim = %+v, %v", claim, err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store = openTestStore(t, path, clock)
	enqueueTestEvents(t, store, latest)
	checkEmptyQueue(t, store)
	now = now.Add(leasePeriod)
	checkSend(t, store, original, true, nil)
	checkSend(t, store, latest, false, nil)
	checkEmptyQueue(t, store)
}

func TestPruneAndListKeepActiveAndUnfinishedRecords(t *testing.T) {
	now := time.Now()
	store := openTestStore(t, filepath.Join(t.TempDir(), "queue.sqlite"), func() time.Time { return now })
	active := testEvent("active", firing, "active")
	unfinished := testEvent("unfinished", firing, "unfinished")
	enqueueTestEvents(t, store, active, unfinished)
	checkSend(t, store, active, true, nil)
	checkSend(t, store, unfinished, true, errors.New("unavailable"))
	enqueueTestEvents(t, store, testEvent("unfinished", resolved, "unfinished"))
	enqueueTestEvents(t, store, testEvent("stale", resolved, "stale"))
	now = now.Add(time.Second)
	enqueueTestEvents(t, store, testEvent("new", resolved, "new"))
	recent, err := store.List(t.Context(), 1)
	if err != nil || len(recent) != 1 || recent[0].ID != "new" || !recent[0].UpdatedAt.Equal(now) {
		t.Fatalf("unexpected recent records: %+v, %v", recent, err)
	}
	if err := store.Prune(t.Context(), now); err != nil {
		t.Fatal(err)
	}
	records := recordsByID(t, store)
	if len(records) != 3 || records["active"].Delivery != sent || records["new"].Delivery != skipped ||
		records["unfinished"].Delivery != retrying {
		t.Fatalf("unexpected records after prune: %+v", records)
	}
}

func TestBatchEnqueueIsAtomic(t *testing.T) {
	store := openTestStore(t, filepath.Join(t.TempDir(), "queue.sqlite"), nil)
	valid := testEvent("valid", firing, "valid")
	invalid := testEvent("invalid", "unknown", "invalid")
	if err := store.Enqueue(t.Context(), []Event{valid, invalid}); err == nil {
		t.Fatal("Enqueue accepted an invalid event")
	}
	if records := recordsByID(t, store); len(records) != 0 {
		t.Fatalf("invalid batch persisted records: %+v", records)
	}
	checkEmptyQueue(t, store)
}

func TestSafeFailureClassificationSurvivesReopen(t *testing.T) {
	cases := []struct {
		name     string
		err      error
		failure  Failure
		delivery string
	}{
		{"already exists", ErrCardAlreadyExists, ErrCardAlreadyExists, failed},
		{"unknown", ErrOutcomeUnknown, ErrOutcomeUnknown, retrying},
		{"deadline", context.DeadlineExceeded, ErrOutcomeUnknown, retrying},
		{"token", ErrTokenFailed, ErrTokenFailed, retrying},
		{"missing", ErrCardMissing, ErrCardMissing, failed},
		{"changed", ErrTargetChanged, ErrTargetChanged, failed},
		{"other", errors.New("provider details"), failureOther, retrying},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			now := time.Now()
			clock := func() time.Time { return now }
			path := filepath.Join(t.TempDir(), "queue.sqlite")
			store := openTestStore(t, path, clock)
			event := testEvent("incident", firing, "initial")
			enqueueTestEvents(t, store, event)
			checkSend(t, store, event, true, fmt.Errorf("sensitive provider data: %w", tt.err))
			if err := store.Close(); err != nil {
				t.Fatal(err)
			}
			store = openTestStore(t, path, clock)
			record := recordsByID(t, store)[event.ID]
			if record.Delivery != tt.delivery || record.Error != tt.failure.Error() || record.Attempts != 1 {
				t.Fatalf("unexpected classified record: %+v", record)
			}
			var persisted string
			if err := store.db.QueryRowContext(t.Context(), `SELECT last_failure FROM deliveries WHERE id = ?`,
				event.ID).Scan(&persisted); err != nil {
				t.Fatal(err)
			}
			if persisted != string(tt.failure) {
				t.Fatalf("persisted failure = %q, want %q", persisted, tt.failure)
			}
			now = now.Add(time.Minute)
			if tt.delivery == failed {
				checkEmptyQueue(t, store)
				if err := store.Retry(t.Context(), event.ID); err != nil {
					t.Fatal(err)
				}
			}
			checkSend(t, store, event, true, nil)
			if record := recordsByID(t, store)[event.ID]; record.Error != "" || record.Delivery != sent {
				t.Errorf("unexpected record after successful retry: %+v", record)
			}
		})
	}
}

func TestOpenPreservesQueueWithoutFailureColumn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "queue.sqlite")
	store := openTestStore(t, path, nil)
	event := testEvent("incident", firing, "initial")
	enqueueTestEvents(t, store, event)
	if _, err := store.db.Exec(`ALTER TABLE deliveries DROP COLUMN last_failure`); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store = openTestStore(t, path, nil)
	checkSend(t, store, event, true, nil)
}

func TestExpiredFinalAttemptCanBeRetriedManually(t *testing.T) {
	now := time.Now()
	store := openTestStore(t, filepath.Join(t.TempDir(), "queue.sqlite"), func() time.Time { return now })
	event := testEvent("incident", firing, "initial")
	enqueueTestEvents(t, store, event)
	for range maxAttempts {
		job, err := store.claim(t.Context())
		if err != nil || job == nil {
			t.Fatalf("claim = %+v, %v; want a job", job, err)
		}
		now = now.Add(leasePeriod)
	}
	checkEmptyQueue(t, store)
	if record := recordsByID(t, store)[event.ID]; record.Delivery != failed || record.Error != ErrOutcomeUnknown.Error() {
		t.Fatalf("unexpected record for interrupted final attempt: %+v", record)
	}
	if err := store.Retry(t.Context(), event.ID); err != nil {
		t.Fatal(err)
	}
	checkSend(t, store, event, true, nil)
}

func TestConcurrentOpen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "queue.sqlite")
	var workers sync.WaitGroup
	start := make(chan struct{})
	for range 6 {
		workers.Go(func() {
			<-start
			store, err := Open(path)
			if err != nil {
				t.Error(err)
				return
			}
			if err := store.Close(); err != nil {
				t.Error(err)
			}
		})
	}
	close(start)
	workers.Wait()
}
