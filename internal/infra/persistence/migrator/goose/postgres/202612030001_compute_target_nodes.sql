-- +goose Up
CREATE TABLE of_compute_target_nodes (
    project_id BIGINT NOT NULL,
    region_id BIGINT NOT NULL,
    node_id BIGINT NOT NULL,
    PRIMARY KEY (project_id, region_id, node_id)
);

-- +goose Down
DROP TABLE of_compute_target_nodes;
