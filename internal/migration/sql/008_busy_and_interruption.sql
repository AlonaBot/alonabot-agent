CREATE TABLE IF NOT EXISTS busy_preferences (
    session TEXT,
    user TEXT,
    policy TEXT,
    PRIMARY KEY (session, user)
);

CREATE TABLE IF NOT EXISTS interruptions (
    run_id TEXT PRIMARY KEY,
    session TEXT,
    instance TEXT,
    s_id TEXT,
    generation INTEGER,
    input TEXT,
    assistants TEXT,
    images TEXT,
    delivered NUMERIC,
    ran_tools NUMERIC,
    history_written NUMERIC
);

DROP TABLE IF EXISTS model_usage;
DROP TABLE IF EXISTS conversation_record;
