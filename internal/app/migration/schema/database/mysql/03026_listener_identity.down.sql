DROP TABLE node_listener_grants;
DROP TABLE node_listener_accounts;
DROP INDEX idx_nodes_listener ON nodes;
ALTER TABLE nodes DROP COLUMN listener_id;
ALTER TABLE servers DROP COLUMN listener_revision;
ALTER TABLE servers DROP COLUMN listener_mode;
