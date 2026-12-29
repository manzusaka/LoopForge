-- Optional additive DDL. Startup also adds missing columns via incremental DDL.
-- No historical backfill: NULL report means no valid Microsandbox result yet.
-- Manual rollback (maintenance window, after code rollback):
--   ALTER TABLE runners DROP COLUMN microsandbox_report, DROP COLUMN microsandbox_probe_token;
--   ALTER TABLE engine_instances DROP COLUMN microsandbox_report;

SET @msb_runner_report_ddl = IF(
 (SELECT COUNT(*) FROM information_schema.tables
  WHERE table_schema=DATABASE() AND table_name='runners') > 0
 AND (SELECT COUNT(*) FROM information_schema.columns
  WHERE table_schema=DATABASE() AND table_name='runners' AND column_name='microsandbox_report') = 0,
 'ALTER TABLE runners ADD COLUMN microsandbox_report JSON NULL',
 'SELECT 1');
PREPARE msb_runner_report_stmt FROM @msb_runner_report_ddl;
EXECUTE msb_runner_report_stmt;
DEALLOCATE PREPARE msb_runner_report_stmt;

SET @msb_runner_token_ddl = IF(
 (SELECT COUNT(*) FROM information_schema.tables
  WHERE table_schema=DATABASE() AND table_name='runners') > 0
 AND (SELECT COUNT(*) FROM information_schema.columns
  WHERE table_schema=DATABASE() AND table_name='runners' AND column_name='microsandbox_probe_token') = 0,
 'ALTER TABLE runners ADD COLUMN microsandbox_probe_token VARCHAR(64) NULL',
 'SELECT 1');
PREPARE msb_runner_token_stmt FROM @msb_runner_token_ddl;
EXECUTE msb_runner_token_stmt;
DEALLOCATE PREPARE msb_runner_token_stmt;

SET @msb_engine_report_ddl = IF(
 (SELECT COUNT(*) FROM information_schema.tables
  WHERE table_schema=DATABASE() AND table_name='engine_instances') > 0
 AND (SELECT COUNT(*) FROM information_schema.columns
  WHERE table_schema=DATABASE() AND table_name='engine_instances' AND column_name='microsandbox_report') = 0,
 'ALTER TABLE engine_instances ADD COLUMN microsandbox_report JSON NULL',
 'SELECT 1');
PREPARE msb_engine_report_stmt FROM @msb_engine_report_ddl;
EXECUTE msb_engine_report_stmt;
DEALLOCATE PREPARE msb_engine_report_stmt;
