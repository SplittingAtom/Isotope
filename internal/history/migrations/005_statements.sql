-- SQL that people and agents ran through Isotope. What it returned is not here.
CREATE TABLE statements (
    seq         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    at          timestamptz NOT NULL,
    person_id   text NOT NULL,
    person_name text NOT NULL,
    agent       text NOT NULL,
    token_id    text NOT NULL,
    project     text NOT NULL,
    database    text NOT NULL,
    access      text NOT NULL,
    statement   text NOT NULL,
    outcome     text NOT NULL,
    message     text NOT NULL,
    row_count   bigint NOT NULL,
    cut         boolean NOT NULL,
    took_ms     double precision NOT NULL
);
CREATE INDEX statements_of_project ON statements (project, database, seq DESC);
CREATE INDEX statements_age ON statements (at);
