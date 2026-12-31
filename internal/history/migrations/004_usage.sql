-- The most that was in use at once in each calendar month, each amount on its own.
CREATE TABLE usage_peaks (
    month         date PRIMARY KEY CHECK (extract(day FROM month) = 1),
    databases     bigint NOT NULL,
    cpu_millis    bigint NOT NULL,
    memory_bytes  bigint NOT NULL,
    storage_bytes bigint NOT NULL
);
-- What the backups of each project take in its object store, when last added up.
CREATE TABLE backup_storage (
    project     text PRIMARY KEY,
    bytes       bigint NOT NULL,
    measured_at timestamptz NOT NULL
);
