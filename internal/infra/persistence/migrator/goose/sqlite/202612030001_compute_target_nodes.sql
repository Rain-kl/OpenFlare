-- +goose Up
CREATE TABLE of_compute_target_nodes (
    project_id INTEGER NOT NULL,
    region_id INTEGER NOT NULL,
    node_id INTEGER NOT NULL,
    PRIMARY KEY (project_id, region_id, node_id)
);

-- +goose Down
DROP TABLE of_compute_target_nodes;
