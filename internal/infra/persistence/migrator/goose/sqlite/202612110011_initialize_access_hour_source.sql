-- +goose Up
INSERT INTO of_access_log_hourly(node_id,hour,host,request_count,error_count,bytes_sent,request_length)
SELECT node_id,(coalesce(unixepoch(substr(logged_at,1,19) || ltrim(substr(logged_at,20),'.0123456789')),9223372036854775807) / 3600 * 3600),host,count(*),sum(CASE WHEN status_code>=500 THEN 1 ELSE 0 END),sum(bytes_sent),sum(request_length)
FROM of_node_access_logs WHERE NOT EXISTS (SELECT 1 FROM of_access_hour_store) AND (coalesce(unixepoch(substr(logged_at,1,19) || ltrim(substr(logged_at,20),'.0123456789')),9223372036854775807) / 3600 * 3600)>=(unixepoch('now')/3600-2160+1)*3600
GROUP BY 1,2,3;
INSERT INTO of_access_hour_store(slot,origin) SELECT 1,lower(hex(randomblob(16))) WHERE NOT EXISTS (SELECT 1 FROM of_access_hour_store);

-- +goose Down
CREATE TEMP TABLE access_hour_forward_only(v INTEGER CHECK(v=0));
INSERT INTO access_hour_forward_only VALUES(1);
