CREATE TABLE IF NOT EXISTS model_capabilities (
    provider TEXT,
    name TEXT,
    remote TEXT,
    base_url TEXT,
    manual_entry TEXT,
    upstream TEXT,
    catalog TEXT,
    "match" TEXT,
    synced_at DATETIME,
    PRIMARY KEY (provider, name)
);
