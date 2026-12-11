-- +goose Up
INSERT INTO of_node_capacity_samples (node_id, sample_ms, sample_id, cpu, ram, ram_total, net_total_down, net_total_up, disk_read_bytes, disk_write_bytes) SELECT node_id, sample_ms, sample_id, cpu, ram, ram_total, net_total_down, net_total_up, disk_read_bytes, disk_write_bytes FROM of_node_capacity_raw_input_projection WHERE sample_ms >= (CAST(floor(extract(epoch FROM now())/3600) AS BIGINT)-719)*3600000 ON CONFLICT DO NOTHING;

-- Preserve the counter edge into the first retained bucket without copying
-- expired IDs, timestamps or usage measurements. An opaque hour is a barrier.
INSERT INTO of_node_capacity_boundaries
 (node_id,boundary_hour,net_total_down,net_total_up,disk_read_bytes,disk_write_bytes)
 WITH bounds AS (SELECT (CAST(floor(extract(epoch FROM now())/3600) AS BIGINT)-719)*3600 AS cut),
 retained AS (SELECT DISTINCT node_id FROM of_node_capacity_samples WHERE sample_ms>=1000*(SELECT cut FROM bounds)),
 older AS (
 SELECT node_id,sample_ms,net_total_down,net_total_up,disk_read_bytes,disk_write_bytes,
 dense_rank() OVER(PARTITION BY node_id ORDER BY sample_ms DESC,sample_id DESC) AS ord
 FROM of_node_capacity_raw_input_projection WHERE node_id IN (SELECT node_id FROM retained)
 AND sample_ms<1000*(SELECT cut FROM bounds)
 ), barriers AS (
 SELECT node_id,(max(hour)+3600)*1000 AS min_known_ms FROM of_node_capacity_hours WHERE baseline AND hour<(SELECT cut FROM bounds) GROUP BY node_id
 )
 SELECT DISTINCT node_id,(SELECT cut FROM bounds),net_total_down,net_total_up,disk_read_bytes,disk_write_bytes
 FROM older LEFT JOIN barriers USING(node_id) WHERE ord=1 AND sample_ms>=coalesce(min_known_ms,0) ON CONFLICT DO NOTHING;
-- +goose Down
-- Never delete independently retained history when rolling back a seed.
SELECT 1;
