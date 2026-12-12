-- +goose Up
-- A retained raw row is not automatically evidence that the old MV counted
-- it (e.g. raw and MV restored at different times). Expired observations may
-- be absent, but a subset must fit both memory populations, all four extrema,
-- and a fully observed population's old floating sum (allow reduction error).
WITH raw AS (
 SELECT node_id,toStartOfHour(captured_at) AS h,toInt128(count()) AS n,toInt128(countIf(ram_total>0)) AS valid,
 sum(cpu) AS cp,sum(abs(cpu)) AS acp,sum(if(ram_total>0,ram*100.0/ram_total,0)) AS mem,sum(abs(if(ram_total>0,ram*100.0/ram_total,0))) AS amem,
 min(net_total_down) AS lo0,max(net_total_down) AS hi0,
 min(net_total_up) AS lo1,max(net_total_up) AS hi1,
 min(disk_read_bytes) AS lo2,max(disk_read_bytes) AS hi2,
 min(disk_write_bytes) AS lo3,max(disk_write_bytes) AS hi3
 FROM of_node_metric_snapshots GROUP BY node_id,h
), old AS (
 SELECT node_id,hour AS h,sum(toInt128(cpu_usage_count)) AS pop,sum(toInt128(memory_usage_count)) AS known,
 sum(cpu_usage_sum) AS old_cp,sum(memory_usage_sum) AS old_mem,
 min(network_rx_min) AS min0,max(network_rx_max) AS max0,
 min(network_tx_min) AS min1,max(network_tx_max) AS max1,
 min(disk_read_min) AS min2,max(disk_read_max) AS max2,
 min(disk_write_min) AS min3,max(disk_write_max) AS max3
 FROM of_node_metric_capacity_hourly GROUP BY node_id,h
)
SELECT throwIf(count()>0,'retained raw capacity contradicts the old MV: no rows marked covered and original retained')
 FROM raw INNER JOIN old USING(node_id,h)
 WHERE valid>known OR n-valid>pop-known
 OR (n=pop AND abs(cp-old_cp)>1.7763568394002505e-15*toFloat64(n+1)*acp+1e-307*toFloat64(n+1) AND n<1125899906842623)
 OR (valid=known AND abs(mem-old_mem)>1.7763568394002505e-15*toFloat64(valid+1)*amem+1e-307*toFloat64(valid+1) AND valid<1125899906842623)
 OR lo0<min0 OR hi0>max0 OR toInt128(lo0>min0)+toInt128(hi0<max0)>pop-n
 OR lo1<min1 OR hi1>max1 OR toInt128(lo1>min1)+toInt128(hi1<max1)>pop-n
 OR lo2<min2 OR hi2>max2 OR toInt128(lo2>min2)+toInt128(hi2<max2)>pop-n
 OR lo3<min3 OR hi3>max3 OR toInt128(lo3>min3)+toInt128(hi3<max3)>pop-n;
INSERT INTO of_node_capacity_hours (node_id,hour,source_algorithm,revision,cpu_usage_sum,cpu_usage_count,memory_usage_sum,memory_usage_count,network_rx_bytes,network_tx_bytes,disk_read_bytes,disk_write_bytes,network_rx_min,network_rx_max,network_tx_min,network_tx_max,disk_read_min,disk_read_max,disk_write_min,disk_write_max,baseline) SELECT *,arrayJoin([false,true]) AS is_baseline FROM of_node_capacity_seed_202612120021;
INSERT INTO of_node_capacity_samples (node_id, sample_ms, sample_id, cpu, ram, ram_total, net_total_down, net_total_up, disk_read_bytes, disk_write_bytes,published_revision) SELECT node_id, sample_ms, sample_id, cpu, ram, ram_total, net_total_down, net_total_up, disk_read_bytes, disk_write_bytes,if((node_id,intDiv(sample_ms,3600000)*3600) IN (SELECT node_id,hour FROM of_node_capacity_hours WHERE baseline),toInt64(1),toInt64(0)) FROM of_node_capacity_raw_input_projection WHERE sample_ms >= (intDiv(toInt64(toUnixTimestamp(now())),3600)-719)*3600000;
-- Preserve the counter edge into the first retained bucket without copying
-- expired IDs, timestamps or usage measurements. An opaque hour is a barrier.
INSERT INTO of_node_capacity_boundaries
 (node_id,boundary_hour,net_total_down,net_total_up,disk_read_bytes,disk_write_bytes)
 WITH bounds AS (SELECT (intDiv(toInt64(toUnixTimestamp(now())),3600)-719)*3600 AS cut),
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
 FROM older LEFT JOIN barriers USING(node_id) WHERE ord=1 AND sample_ms>=coalesce(min_known_ms,0);
-- +goose Down
SELECT 1;
