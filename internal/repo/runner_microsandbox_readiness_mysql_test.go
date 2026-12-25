package repo

import (
	"database/sql"
	"os"
	"testing"
	"time"

	"agentflow/internal/domain"

	"github.com/go-sql-driver/mysql"
)

func TestMySQLRunnerMicrosandboxReadinessMigrationIsIdempotent(t *testing.T) {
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
	migration, err := os.ReadFile("../../migrations/058_runner_microsandbox_readiness.sql")
	if err != nil {
		t.Fatal(err)
	}
	for attempt := 1; attempt <= 2; attempt++ {
		if _, err := db.ExecContext(ctx, string(migration)); err != nil {
			t.Fatalf("migration %d: %v", attempt, err)
		}
		var report, checkedAt, checking int
		if err := db.QueryRowContext(ctx,
			"SELECT COUNT(*) FROM information_schema.columns WHERE table_schema=DATABASE() AND table_name='runners' AND column_name IN ('microsandbox_readiness','microsandbox_checked_at','microsandbox_checking')").Scan(&report); err != nil {
			t.Fatal(err)
		}
		if err := db.QueryRowContext(ctx,
			"SELECT (microsandbox_readiness IS NULL) + (microsandbox_checked_at IS NULL), microsandbox_checking FROM runners WHERE id='old-runner'").Scan(&checkedAt, &checking); err != nil {
			t.Fatal(err)
		}
		if report != 3 || checkedAt != 2 || checking != 0 {
			t.Fatalf("migration %d: columns=%d old runner null report/checked=%d checking=%d", attempt, report, checkedAt, checking)
		}
	}
}

func TestRunnerMicrosandboxReadinessPersistsAndCheckingSettles(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	runner := domain.Runner{ID: "msb-ready", Name: "KVM", OS: "linux", Status: domain.RunnerStatusOnline,
		RunnerVersion: domain.RunnerVersionMicrosandbox}
	if err := s.PutRunner(runner); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	// An old-daemon heartbeat leaves the report empty and the state unknown.
	if err := s.RunnerHeartbeat(runner.ID, domain.RunnerHeartbeat{}, now, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	stored, _ := s.Runner(runner.ID)
	if stored.MicrosandboxReadiness != nil {
		t.Fatal("a heartbeat without a report must keep the previous report empty")
	}
	if got := stored.MicrosandboxReadinessState(now); got != domain.MicrosandboxStateUnknown {
		t.Fatalf("state=%s, want unknown", got)
	}
	// A manual refresh marks checking without touching the report.
	if err := s.SaveMicrosandboxReadiness(runner.ID, nil, true); err != nil {
		t.Fatal(err)
	}
	stored, _ = s.Runner(runner.ID)
	if !stored.MicrosandboxChecking {
		t.Fatal("refresh must set the checking marker")
	}
	report := &domain.MicrosandboxReadiness{
		StartedAt: now.Add(-time.Second), CheckedAt: now,
		Checks: []domain.MicrosandboxCheck{
			{Key: domain.MicrosandboxCheckOSArch, Status: domain.MicrosandboxCheckPassed, Version: "linux/amd64"},
			{Key: domain.MicrosandboxCheckRunnerVersion, Status: domain.MicrosandboxCheckPassed, Version: domain.RunnerVersionMicrosandbox},
			{Key: domain.MicrosandboxCheckKVM, Status: domain.MicrosandboxCheckPassed},
			{Key: domain.MicrosandboxCheckRuntime, Status: domain.MicrosandboxCheckPassed, Version: "msb 0.8.6"},
			{Key: domain.MicrosandboxCheckDocker, Status: domain.MicrosandboxCheckFailed, Reason: "Docker 构建环境不可用"},
		},
	}
	// The round result settles the marker and replaces the report; the
	// available boolean follows the report.
	if err := s.RunnerHeartbeat(runner.ID, domain.RunnerHeartbeat{MicrosandboxReadiness: report, MicrosandboxChecking: false}, now, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	stored, _ = s.Runner(runner.ID)
	if stored.MicrosandboxChecking {
		t.Fatal("heartbeat must settle the checking marker")
	}
	if stored.MicrosandboxReadiness == nil || stored.MicrosandboxReadiness.Ready() {
		t.Fatal("a report with a failed docker check must persist as not ready")
	}
	if got := stored.MicrosandboxReadinessState(now); got != domain.MicrosandboxStateNotReady {
		t.Fatalf("state=%s, want not_ready", got)
	}
	if stored.MicrosandboxAvailable {
		t.Fatal("the FR-001 boolean must follow the report's readiness")
	}
}
