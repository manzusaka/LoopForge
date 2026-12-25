-- FR-002: structured Microsandbox readiness reports per runner.
-- Run before deploying the platform and Runner of this version.
-- Old runners never report a readiness payload; NULL/DEFAULT keeps the
-- derived state "unknown" so admission conservatively rejects Microsandbox.
-- The report is derived data: a later heartbeat or manual refresh rebuilds
-- all three columns. Rollback may drop them without losing source data.

SET @runner_msb_readiness_ddl = IF(
 (SELECT COUNT(*) FROM information_schema.tables
  WHERE table_schema=DATABASE() AND table_name='runners') > 0
 AND (SELECT COUNT(*) FROM information_schema.columns
  WHERE table_schema=DATABASE() AND table_name='runners' AND column_name='microsandbox_readiness') = 0,
 'ALTER TABLE runners ADD COLUMN microsandbox_readiness JSON NULL',
 'SELECT 1');
PREPARE runner_msb_readiness_stmt FROM @runner_msb_readiness_ddl;
EXECUTE runner_msb_readiness_stmt;
DEALLOCATE PREPARE runner_msb_readiness_stmt;

SET @runner_msb_checked_at_ddl = IF(
 (SELECT COUNT(*) FROM information_schema.tables
  WHERE table_schema=DATABASE() AND table_name='runners') > 0
 AND (SELECT COUNT(*) FROM information_schema.columns
  WHERE table_schema=DATABASE() AND table_name='runners' AND column_name='microsandbox_checked_at') = 0,
 'ALTER TABLE runners ADD COLUMN microsandbox_checked_at DATETIME(3) NULL',
 'SELECT 1');
PREPARE runner_msb_checked_at_stmt FROM @runner_msb_checked_at_ddl;
EXECUTE runner_msb_checked_at_stmt;
DEALLOCATE PREPARE runner_msb_checked_at_stmt;

SET @runner_msb_checking_ddl = IF(
 (SELECT COUNT(*) FROM information_schema.tables
  WHERE table_schema=DATABASE() AND table_name='runners') > 0
 AND (SELECT COUNT(*) FROM information_schema.columns
  WHERE table_schema=DATABASE() AND table_name='runners' AND column_name='microsandbox_checking') = 0,
 'ALTER TABLE runners ADD COLUMN microsandbox_checking BOOLEAN NOT NULL DEFAULT FALSE',
 'SELECT 1');
PREPARE runner_msb_checking_stmt FROM @runner_msb_checking_ddl;
EXECUTE runner_msb_checking_stmt;
DEALLOCATE PREPARE runner_msb_checking_stmt;
