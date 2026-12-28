-- +goose Up
-- The jobs that failed for good, which the job manager writes with
-- jobs.KeepFailed. args can hold private data: rows are deleted after the time
-- KeepFailed gives, and nothing shows them.
CREATE TABLE failed_jobs (
    id        uuid PRIMARY KEY,
    name      text NOT NULL,
    args      jsonb,
    error     text NOT NULL,
    attempts  integer NOT NULL,
    failed_at timestamptz NOT NULL
);

CREATE INDEX failed_jobs_failed_at ON failed_jobs (failed_at);

-- +goose Down
DROP TABLE failed_jobs;
