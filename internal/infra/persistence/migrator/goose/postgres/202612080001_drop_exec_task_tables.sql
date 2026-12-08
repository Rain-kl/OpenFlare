-- +goose Up
DROP TABLE IF EXISTS of_exec_task_results;
DROP TABLE IF EXISTS of_exec_tasks;

-- +goose Down
CREATE TABLE IF NOT EXISTS of_exec_tasks (
    task_id VARCHAR(64) PRIMARY KEY,
    clients TEXT NOT NULL DEFAULT '[]',
    command TEXT NOT NULL,
    created_by BIGINT NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_of_exec_tasks_created_at ON of_exec_tasks (created_at DESC);

CREATE TABLE IF NOT EXISTS of_exec_task_results (
    id BIGSERIAL PRIMARY KEY,
    task_id VARCHAR(64) NOT NULL,
    client VARCHAR(64) NOT NULL,
    result TEXT NOT NULL DEFAULT '',
    exit_code INTEGER NULL,
    finished_at TIMESTAMPTZ NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_of_exec_task_results_task_client ON of_exec_task_results (task_id, client);
CREATE INDEX IF NOT EXISTS idx_of_exec_task_results_client ON of_exec_task_results (client, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_of_exec_task_results_created_at ON of_exec_task_results (created_at);
