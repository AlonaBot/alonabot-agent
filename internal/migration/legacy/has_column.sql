SELECT EXISTS (
    SELECT 1 FROM pragma_table_info(?) WHERE name = ? COLLATE NOCASE
);
