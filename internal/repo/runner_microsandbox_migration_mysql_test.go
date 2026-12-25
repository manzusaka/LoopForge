package repo

import (
	"database/sql"
	"os"
	"testing"

	"github.com/go-sql-driver/mysql"
)

func TestMySQLRunnerMicrosandboxCapabilityMigrationIsIdempotent(t *testing.T) {
	dsn := os.Getenv("AGENTFLOW_RUNNER_MIGRATION_TEST_DSN")
	if dsn == "" {
		t.Skip("requires an empty, disposable MySQL database")
	}
	config, err := mysql.ParseDSN(dsn)
	if err != nil {
		t.Fatal(err)
	}
	config.MultiStatements = true
	db, err := sql.Open("mysql", config.FormatDSN())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := t.Context()
	var tables int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = DATABASE()").Scan(&tables); err != nil {
		t.Fatal(err)
	}
	if config.DBName == "" || tables != 0 {
		t.Fatal("requires an empty, disposable MySQL database")
	}
	if _, err := db.ExecContext(ctx, "CREATE TABLE runners (id VARCHAR(64) PRIMARY KEY, native_sandbox_available BOOLEAN NOT NULL DEFAULT FALSE)"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "INSERT INTO runners (id, native_sandbox_available) VALUES ('old-runner', TRUE)"); err != nil {
		t.Fatal(err)
	}
	migration, err := os.ReadFile("../../migrations/057_runner_microsandbox_capability.sql")
	if err != nil {
		t.Fatal(err)
	}
	for attempt := 1; attempt <= 2; attempt++ {
		if _, err := db.ExecContext(ctx, string(migration)); err != nil {
			t.Fatalf("migration %d: %v", attempt, err)
		}
		var columns, available int
		if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM information_schema.columns WHERE table_schema=DATABASE() AND table_name='runners' AND column_name='microsandbox_available'").Scan(&columns); err != nil {
			t.Fatal(err)
		}
		if err := db.QueryRowContext(ctx, "SELECT microsandbox_available FROM runners WHERE id='old-runner'").Scan(&available); err != nil {
			t.Fatal(err)
		}
		if columns != 1 || available != 0 {
			t.Fatalf("migration %d: columns=%d old runner capability=%d", attempt, columns, available)
		}
	}
}
