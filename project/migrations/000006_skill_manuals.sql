-- Skill manuals are independent of the catalog's skills and revisions.
CREATE TABLE skill_manuals (
    path TEXT NOT NULL,
    source TEXT NOT NULL CHECK (source IN ('builtin', 'override')),
    body TEXT NOT NULL CHECK (octet_length(body) BETWEEN 1 AND 262144),
    revision BIGINT NOT NULL DEFAULT 1 CHECK (revision > 0),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (path, source),
    CHECK (length(path) BETWEEN 1 AND 160)
);
