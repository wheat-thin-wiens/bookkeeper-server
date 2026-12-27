-- name: EnqueueJob :one
INSERT INTO jobs (kind, payload, max_attempts, run_after, dedupe_key)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (dedupe_key) WHERE dedupe_key IS NOT NULL AND status IN ('pending', 'running')
DO NOTHING
RETURNING *;

-- name: ClaimNextJob :one
WITH next_job AS (
    SELECT id
    FROM jobs
    WHERE status = 'pending'
      AND run_after <= now()
    ORDER BY run_after ASC, created_at ASC
    FOR UPDATE SKIP LOCKED
    LIMIT 1
)
UPDATE jobs j
SET
    status = 'running',
    attempts = j.attempts + 1,
    locked_at = now(),
    updated_at = now()
FROM next_job
WHERE j.id = next_job.id
RETURNING j.*;

-- name: CompleteJob :exec
UPDATE jobs
SET
    status = 'completed',
    last_error = NULL,
    updated_at = now()
WHERE id = $1;

-- name: RetryJob :exec
UPDATE jobs
SET
    status = 'pending',
    run_after = $2,
    last_error = $3,
    updated_at = now()
WHERE id = $1;

-- name: FailJob :exec
UPDATE jobs
SET
    status = 'failed',
    last_error = $2,
    updated_at = now()
WHERE id = $1;

-- name: RequeueStaleJobs :execrows
UPDATE jobs
SET
    status = 'pending',
    locked_at = NULL,
    updated_at = now()
WHERE status = 'running'
  AND locked_at < $1;

-- name: GetJobByID :one
SELECT * FROM jobs
WHERE id = $1;

-- name: ListJobs :many
SELECT * FROM jobs
ORDER BY created_at DESC
LIMIT $1 OFFSET $2;
