CREATE TABLE access_tokens (
    id          text PRIMARY KEY,
    secret_hash bytea NOT NULL UNIQUE CHECK (octet_length(secret_hash) = 32),
    person_id   text NOT NULL,
    name        text NOT NULL,
    project     text NOT NULL,
    database    text NOT NULL DEFAULT '',
    read_only   boolean NOT NULL,
    created_at  timestamptz NOT NULL,
    expires_at  timestamptz NOT NULL
);
CREATE INDEX access_tokens_person ON access_tokens (person_id, created_at);
