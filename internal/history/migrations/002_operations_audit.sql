CREATE TABLE operations (
    seq            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name           text NOT NULL,
    project        text NOT NULL,
    database       text NOT NULL,
    type           text NOT NULL,
    requester_kind text NOT NULL,
    requester_id   text NOT NULL,
    requester_name text NOT NULL,
    agent          text NOT NULL,
    phase          text NOT NULL,
    message        text NOT NULL,
    steps          jsonb NOT NULL,
    started_at     timestamptz,
    finished_at    timestamptz NOT NULL,
    UNIQUE (project, name)
);
CREATE INDEX operations_database ON operations (project, database, seq DESC);
CREATE INDEX operations_finished ON operations (finished_at);

CREATE TABLE audit (
    seq         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    at          timestamptz NOT NULL,
    person_id   text NOT NULL,
    person_name text NOT NULL,
    agent       text NOT NULL,
    token_id    text NOT NULL,
    action      text NOT NULL,
    project     text NOT NULL,
    database    text NOT NULL,
    target      text NOT NULL,
    detail      text NOT NULL,
    operation   text NOT NULL,
    outcome     text NOT NULL,
    message     text NOT NULL
);
CREATE INDEX audit_project ON audit (project, seq DESC);
CREATE INDEX audit_at ON audit (at);
