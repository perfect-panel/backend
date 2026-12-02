ALTER TABLE servers ADD COLUMN listener_mode BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE servers ADD COLUMN listener_revision BIGINT NOT NULL DEFAULT 0;
ALTER TABLE nodes ADD COLUMN listener_id VARCHAR(36) NOT NULL DEFAULT '';
CREATE INDEX idx_nodes_listener ON nodes (server_id, listener_id);
CREATE TABLE node_listener_accounts (
 server_id BIGINT NOT NULL, listener_id VARCHAR(36) NOT NULL, revision BIGINT NOT NULL,
 protocol VARCHAR(100) NOT NULL, receipt_scope VARCHAR(100) NOT NULL, ratio DOUBLE PRECISION NOT NULL,
 PRIMARY KEY (server_id, listener_id, revision)
);
CREATE TABLE node_listener_grants (
 server_id BIGINT NOT NULL, listener_id VARCHAR(36) NOT NULL, revision BIGINT NOT NULL,
 subscribe_id BIGINT NOT NULL, user_id BIGINT NOT NULL,
 PRIMARY KEY (server_id, listener_id, revision, subscribe_id)
);
