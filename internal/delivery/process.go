package delivery

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

type claim struct {
	event      Event
	create     bool
	attempts   int
	leaseUntil int64
}

// ProcessOne sends one due card using the stable Event.ID. The sender must treat
// a confirmed create for that ID as success, since a crash can interrupt the
// local record of a remote success. The sender should honor its context deadline.
// The returned error reports local queue failures. Send failures are recorded
// in the queue with a retry schedule and appear in List.
func (s *Store) ProcessOne(ctx context.Context, send func(context.Context, bool, Event) error) (bool, error) {
	job, err := s.claim(ctx)
	if err != nil || job == nil {
		return false, err
	}
	sendCtx, cancelSend := context.WithTimeout(ctx, sendTimeout)
	defer cancelSend()
	sendErr := send(sendCtx, job.create, job.event)
	cancelSend()

	// A cancelled caller can still leave a known delivery result to record.
	finishCtx, cancelFinish := context.WithTimeout(context.WithoutCancel(ctx), dbTimeout)
	defer cancelFinish()
	return true, s.finish(finishCtx, job, classifyFailure(sendErr))
}

func (s *Store) claim(ctx context.Context) (*claim, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin delivery claim: %w", err)
	}
	defer tx.Rollback()
	now := s.now()
	// A crashed update can be superseded by the new desired state after its
	// lease expires. Hold a crashed create to the original payload and ID.
	if _, err := tx.ExecContext(ctx, `UPDATE deliveries SET lease_until = 0,
		pending_event = NULL, pending_revision = 0, attempts = 0, last_failure = '', delivery = 'queued', next_attempt = ?
		WHERE delivery IN ('queued', 'retrying') AND lease_until > 0 AND lease_until <= ?
		AND created_at > 0 AND revision <> pending_revision`, now.UnixNano(), now.UnixNano()); err != nil {
		return nil, fmt.Errorf("recover superseded deliveries: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE deliveries SET lease_until = 0, delivery = 'failed',
		last_failure = ?, updated_at = ?
		WHERE delivery IN ('queued', 'retrying') AND lease_until > 0 AND lease_until <= ? AND attempts >= ?`,
		ErrOutcomeUnknown, now.UnixNano(), now.UnixNano(), maxAttempts); err != nil {
		return nil, fmt.Errorf("expire exhausted deliveries: %w", err)
	}
	var id string
	var payload []byte
	var revision, createdAt int64
	var attempts int
	err = tx.QueryRowContext(ctx, `SELECT id, coalesce(pending_event, event),
		CASE WHEN pending_event IS NULL THEN revision ELSE pending_revision END, created_at, attempts
		FROM deliveries WHERE delivery IN ('queued', 'retrying') AND next_attempt <= ? AND lease_until <= ?
		ORDER BY next_attempt, updated_at, id LIMIT 1`, now.UnixNano(), now.UnixNano()).
		Scan(&id, &payload, &revision, &createdAt, &attempts)
	if errors.Is(err, sql.ErrNoRows) {
		if err := tx.Commit(); err != nil {
			return nil, fmt.Errorf("commit delivery recovery: %w", err)
		}
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("find due delivery: %w", err)
	}
	job := &claim{
		create:     createdAt == 0,
		attempts:   attempts + 1,
		leaseUntil: now.Add(leasePeriod).UnixNano(),
	}
	if err := json.Unmarshal(payload, &job.event); err != nil {
		return nil, fmt.Errorf("decode delivery event: %w", err)
	}
	_, err = tx.ExecContext(ctx, `UPDATE deliveries SET attempts = ?, lease_until = ?, pending_event = ?,
		pending_revision = ? WHERE id = ?`, job.attempts, job.leaseUntil, payload, revision, id)
	if err != nil {
		return nil, fmt.Errorf("claim delivery: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit delivery claim: %w", err)
	}
	return job, nil
}

func (s *Store) finish(ctx context.Context, job *claim, failure Failure) error {
	now := s.now()
	nextAttempt := now.UnixNano()
	var createdAt int64
	delivery := sent
	switch {
	case failure == "":
		if job.create {
			createdAt = now.UnixNano()
		}
	case failure.requiresManualRetry() || job.attempts >= maxAttempts:
		delivery = failed
	default:
		delivery = retrying
		delay := 5 * time.Second * (1 << (job.attempts - 1))
		nextAttempt = now.Add(delay).UnixNano()
	}

	// If a newer event arrived during the call, it can run immediately once
	// the create is confirmed, or after any update attempt has returned.
	// The lease fences off a caller whose claim has already been replaced.
	_, err := s.db.ExecContext(ctx, `UPDATE deliveries SET lease_until = 0,
		created_at = max(created_at, ?1), updated_at = ?2,
		delivery = CASE WHEN revision <> pending_revision AND (created_at > 0 OR ?1 > 0) THEN 'queued' ELSE ?3 END,
		attempts = CASE WHEN revision <> pending_revision AND (created_at > 0 OR ?1 > 0) THEN 0 ELSE attempts END,
		next_attempt = CASE WHEN revision <> pending_revision AND (created_at > 0 OR ?1 > 0) THEN ?2 ELSE ?4 END,
		last_failure = CASE WHEN revision <> pending_revision AND (created_at > 0 OR ?1 > 0) THEN '' ELSE ?7 END,
		pending_event = CASE WHEN ?3 = 'sent' OR (revision <> pending_revision AND created_at > 0)
			THEN NULL ELSE pending_event END,
		pending_revision = CASE WHEN ?3 = 'sent' OR (revision <> pending_revision AND created_at > 0)
			THEN 0 ELSE pending_revision END
		WHERE id = ?5 AND lease_until = ?6`, createdAt, now.UnixNano(), delivery, nextAttempt,
		job.event.ID, job.leaseUntil, failure)
	if err != nil {
		return fmt.Errorf("record delivery outcome: %w", err)
	}
	return nil
}
