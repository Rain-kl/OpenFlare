-- +goose Up
-- Block concurrent old/new writers across the snapshot and activation.
LOCK TABLE of_node_access_logs IN SHARE ROW EXCLUSIVE MODE;
INSERT INTO of_access_log_hourly(node_id,hour,host,request_count,error_count,bytes_sent,request_length)
SELECT node_id,date_trunc('hour',logged_at,'UTC'),host,count(*),sum(CASE WHEN status_code>=500 THEN 1 ELSE 0 END),sum(bytes_sent),sum(request_length)
FROM of_node_access_logs WHERE NOT EXISTS (SELECT 1 FROM of_access_hour_store) AND date_trunc('hour',logged_at,'UTC')>=date_trunc('hour',now(),'UTC')-interval '2160 hours'+interval '1 hour'
GROUP BY 1,2,3;
INSERT INTO of_access_hour_store(slot,origin) SELECT 1,replace(gen_random_uuid()::text,'-','') WHERE NOT EXISTS (SELECT 1 FROM of_access_hour_store);

-- +goose Down
-- +goose StatementBegin
DO $$ BEGIN RAISE EXCEPTION 'Retained hourly counters: this migration is forward only'; END $$;
-- +goose StatementEnd
