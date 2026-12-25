-- Run before deploying the platform and Runner that use this capability.
-- Rollback keeps the additive column; no existing rows are rewritten.
SET @runner_microsandbox_capability_ddl = IF(
 (SELECT COUNT(*) FROM information_schema.tables
  WHERE table_schema=DATABASE() AND table_name='runners') > 0
 AND (SELECT COUNT(*) FROM information_schema.columns
  WHERE table_schema=DATABASE() AND table_name='runners' AND column_name='microsandbox_available') = 0,
 'ALTER TABLE runners ADD COLUMN microsandbox_available BOOLEAN NOT NULL DEFAULT FALSE',
 'SELECT 1');
PREPARE runner_microsandbox_capability_stmt FROM @runner_microsandbox_capability_ddl;
EXECUTE runner_microsandbox_capability_stmt;
DEALLOCATE PREPARE runner_microsandbox_capability_stmt;
