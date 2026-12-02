package sqlitestore

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/konglong87/super-niuma/internal/super/workorder"
)

const (
	applicationID = 0x53555052 // SUPR, not the legacy Session database.
	schemaVersion = 9
)

func initialize(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var appID, version, tables int
	if err := tx.QueryRowContext(ctx, "PRAGMA application_id").Scan(&appID); err != nil {
		return err
	}
	if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_schema WHERE name NOT LIKE 'sqlite_%'`).Scan(&tables); err != nil {
		return err
	}
	switch {
	case appID == applicationID && version == schemaVersion:
		if err := validateV9Schema(ctx, tx); err != nil {
			return err
		}
	case appID == applicationID && version == 8:
		if err := validateV8Schema(ctx, tx); err != nil {
			return err
		}
		if err := migrateV9(ctx, tx); err != nil {
			return err
		}
	case appID == applicationID && version == 7:
		if err := validateV7Schema(ctx, tx); err != nil {
			return err
		}
		if err := migrateV8(ctx, tx); err != nil {
			return err
		}
		if err := migrateV9(ctx, tx); err != nil {
			return err
		}
	case appID == applicationID && version == 6:
		if err := validateV6Schema(ctx, tx); err != nil {
			return err
		}
		if err := migrateV7(ctx, tx); err != nil {
			return err
		}
		if err := migrateV8(ctx, tx); err != nil {
			return err
		}
		if err := migrateV9(ctx, tx); err != nil {
			return err
		}
	case appID == applicationID && version == 5:
		if err := validateV5Schema(ctx, tx); err != nil {
			return err
		}
		if err := migrateV6(ctx, tx); err != nil {
			return err
		}
		if err := migrateV7(ctx, tx); err != nil {
			return err
		}
		if err := migrateV8(ctx, tx); err != nil {
			return err
		}
		if err := migrateV9(ctx, tx); err != nil {
			return err
		}
	case appID == applicationID && version == 4:
		if err := validateV4Schema(ctx, tx); err != nil {
			return err
		}
		if err := migrateV5(ctx, tx); err != nil {
			return err
		}
		if err := migrateV6(ctx, tx); err != nil {
			return err
		}
		if err := migrateV7(ctx, tx); err != nil {
			return err
		}
		if err := migrateV8(ctx, tx); err != nil {
			return err
		}
		if err := migrateV9(ctx, tx); err != nil {
			return err
		}
	case appID == applicationID && version == 3:
		if err := validateV3Schema(ctx, tx); err != nil {
			return err
		}
		if err := migrateV4(ctx, tx); err != nil {
			return err
		}
		if err := migrateV5(ctx, tx); err != nil {
			return err
		}
		if err := migrateV6(ctx, tx); err != nil {
			return err
		}
		if err := migrateV7(ctx, tx); err != nil {
			return err
		}
		if err := migrateV8(ctx, tx); err != nil {
			return err
		}
		if err := migrateV9(ctx, tx); err != nil {
			return err
		}
	case appID == applicationID && version == 2:
		if err := validateV2Schema(ctx, tx); err != nil {
			return err
		}
		if err := migrateControl(ctx, tx); err != nil {
			return err
		}
		if err := MigrateRouter(ctx, tx); err != nil {
			return err
		}
		if err := migrateV4(ctx, tx); err != nil {
			return err
		}
		if err := migrateV5(ctx, tx); err != nil {
			return err
		}
		if err := migrateV6(ctx, tx); err != nil {
			return err
		}
		if err := migrateV7(ctx, tx); err != nil {
			return err
		}
		if err := migrateV8(ctx, tx); err != nil {
			return err
		}
		if err := migrateV9(ctx, tx); err != nil {
			return err
		}
	case appID == applicationID && version == 1:
		if err := migrateV1(ctx, tx); err != nil {
			return err
		}
		if err := migrateControl(ctx, tx); err != nil {
			return err
		}
		if err := MigrateRouter(ctx, tx); err != nil {
			return err
		}
		if err := migrateV4(ctx, tx); err != nil {
			return err
		}
		if err := migrateV5(ctx, tx); err != nil {
			return err
		}
		if err := migrateV6(ctx, tx); err != nil {
			return err
		}
		if err := migrateV7(ctx, tx); err != nil {
			return err
		}
		if err := migrateV8(ctx, tx); err != nil {
			return err
		}
		if err := migrateV9(ctx, tx); err != nil {
			return err
		}
	case appID == 0 && version == 0 && tables == 0:
		if _, err := tx.ExecContext(ctx, schema()); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, busSchema()); err != nil {
			return err
		}
		if err := migrateControl(ctx, tx); err != nil {
			return err
		}
		if err := MigrateRouter(ctx, tx); err != nil {
			return err
		}
		if err := migrateV4(ctx, tx); err != nil {
			return err
		}
		if err := migrateV5(ctx, tx); err != nil {
			return err
		}
		if err := migrateV6(ctx, tx); err != nil {
			return err
		}
		if err := migrateV7(ctx, tx); err != nil {
			return err
		}
		if err := migrateV8(ctx, tx); err != nil {
			return err
		}
		if err := migrateV9(ctx, tx); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA application_id = %d; PRAGMA user_version = %d", applicationID, schemaVersion)); err != nil {
			return err
		}
	default:
		return errOpen
	}
	if err := validateV9Schema(ctx, tx); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", schemaVersion)); err != nil {
		return err
	}
	return tx.Commit()
}

func schema() string {
	return fmt.Sprintf(`
CREATE TABLE work_orders (
 sequence INTEGER PRIMARY KEY AUTOINCREMENT,
 id TEXT NOT NULL UNIQUE,
 idempotency_key_hash TEXT NOT NULL UNIQUE,
 content_hash TEXT NOT NULL,
 title TEXT NOT NULL,
 objective TEXT NOT NULL,
 acceptance_criteria TEXT NOT NULL,
 workspace TEXT NOT NULL,
 status TEXT NOT NULL CHECK(status IN ('%[1]s','%[2]s')),
 execution_status TEXT NOT NULL CHECK(execution_status = '%[3]s'),
 verification_status TEXT NOT NULL CHECK(verification_status = '%[3]s'),
 delivery_status TEXT NOT NULL CHECK(delivery_status = '%[3]s'),
 created_at TEXT NOT NULL,
 updated_at TEXT NOT NULL
);
CREATE TABLE work_order_events (
 sequence INTEGER PRIMARY KEY AUTOINCREMENT,
 work_order_id TEXT NOT NULL REFERENCES work_orders(id),
 kind TEXT NOT NULL CHECK(kind IN ('%[1]s','%[2]s')),
 occurred_at TEXT NOT NULL,
 UNIQUE(work_order_id, kind)
);`, workorder.StatusRecorded, workorder.StatusCancelled, workorder.NotStarted)
}

func validateV3Schema(ctx context.Context, tx *sql.Tx) error {
	if err := validateV2Schema(ctx, tx); err != nil {
		return err
	}
	for _, q := range []string{"SELECT scope,id,owner,revision,status,data FROM super_runs LIMIT 0", "SELECT account,kind,identity,scope,run_id FROM super_ingress LIMIT 0", "SELECT scope,run_id,job_id,workspace,mode,owner,token,epoch FROM super_resources LIMIT 0", "SELECT account,message_id,scope,run_id,content_hash,decision_json FROM super_router_receipts LIMIT 0"} {
		rows, err := tx.QueryContext(ctx, q)
		if err != nil {
			return err
		}
		if err = rows.Close(); err != nil {
			return err
		}
	}
	return nil
}
