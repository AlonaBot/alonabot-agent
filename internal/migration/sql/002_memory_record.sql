CREATE TABLE IF NOT EXISTS memory_record (
    target TEXT,
    scope TEXT,
    instance TEXT,
    entries TEXT NOT NULL,
    PRIMARY KEY (target, scope, instance)
);
