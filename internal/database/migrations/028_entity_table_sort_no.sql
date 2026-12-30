DO $$
DECLARE
    table_name text;
BEGIN
    FOR table_name IN
        SELECT tables.table_name
        FROM information_schema.tables AS tables
        WHERE tables.table_schema = current_schema()
          AND tables.table_type = 'BASE TABLE'
          AND tables.table_name LIKE 'ya_entity_%'
          AND EXISTS (
              SELECT 1
              FROM information_schema.columns AS columns
              WHERE columns.table_schema = tables.table_schema
                AND columns.table_name = tables.table_name
                AND columns.column_name = 'master_id'
          )
    LOOP
        EXECUTE format(
            'ALTER TABLE %I ADD COLUMN IF NOT EXISTS sort_no bigint NOT NULL DEFAULT 0',
            table_name
        );
    END LOOP;
END
$$;
