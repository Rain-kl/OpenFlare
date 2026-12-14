-- +goose Up
-- +goose StatementBegin
DO $$
DECLARE
    r record;
BEGIN
    FOR r IN
        SELECT conname
        FROM pg_constraint c
        JOIN pg_attribute a ON a.attrelid = c.conrelid AND a.attnum = ANY(c.conkey)
        WHERE c.conrelid = 'of_request_details'::regclass
          AND c.contype = 'c'
          AND a.attname = 'detail_json'
    LOOP
        EXECUTE format('ALTER TABLE of_request_details DROP CONSTRAINT %I', r.conname);
    END LOOP;
END $$;
-- +goose StatementEnd
ALTER TABLE of_request_details
    ADD CONSTRAINT chk_request_details_detail_json CHECK (octet_length(detail_json) BETWEEN 1 AND 131072);

-- +goose Down
ALTER TABLE of_request_details
    DROP CONSTRAINT IF EXISTS chk_request_details_detail_json;
ALTER TABLE of_request_details
    ADD CONSTRAINT chk_request_details_detail_json CHECK (octet_length(detail_json) BETWEEN 1 AND 24576);
