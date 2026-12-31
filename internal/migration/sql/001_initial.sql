CREATE TABLE IF NOT EXISTS chat_settings (
    session TEXT PRIMARY KEY,
    reset_generation INTEGER,
    image_count INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS conversation_images (
    session TEXT,
    number INTEGER,
    seq INTEGER,
    mime TEXT,
    bytes BLOB,
    PRIMARY KEY (session, number)
);

CREATE TABLE IF NOT EXISTS persona (
    name TEXT PRIMARY KEY,
    prompt TEXT NOT NULL
);
