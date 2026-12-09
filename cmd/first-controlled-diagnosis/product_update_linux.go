//go:build linux

package main

import (
	"context"
	"database/sql"
	"errors"
	"net/netip"
	"path/filepath"
	"strings"

	"github.com/Autumn-27/artex/auditcheckpoint"
	"github.com/Autumn-27/artex/auditkeys"
	pgdb "github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/diagnosisflow"
	"github.com/Autumn-27/artex/e2checkpoint"
	"github.com/Autumn-27/artex/evidencerevision"
	"github.com/jackc/pgx/v5"
)

// productDatabasePasswordFile은 설치 서비스가 PostgreSQL 관리자 비밀번호를 옮겨 두는 곳이다. deploy/product/install-entrypoint.sh가
// 설치·갱신 때마다 같은 자리에 옮긴다.
const productDatabasePasswordFile = "/tmp/product-private/postgres-password"

// productMigrateDatabase는 설치와 갱신이 같이 쓰는 마이그레이션이다. pgdb.Open이 기본 스키마를 적용한 뒤 감사·증거·E② 체크포인트
// 표, 흐름을 켠 설치면 흐름 원장, LLM 사용·기록 표를 만든다. 모두 멱등이라 기존 설치에 다시 돌려도 행을 바꾸지 않는다.
func productMigrateDatabase(ctx context.Context, admin *pgdb.DB, workflow bool) error {
	for _, m := range []func(context.Context, *sql.DB) error{auditcheckpoint.Migrate, auditkeys.Migrate, evidencerevision.Migrate, e2checkpoint.Migrate} {
		if err := m(ctx, admin.DB); err != nil {
			return err
		}
	}
	if workflow {
		if err := diagnosisflow.Migrate(ctx, admin.DB); err != nil {
			return err
		}
	}
	if err := admin.EnsureLLMUsageTable(); err != nil {
		return err
	}
	return admin.EnsureLLMRecordsTable()
}

// productUpdateInstalled는 이미 설치된 제품을 새 이미지로 갱신할 때(update.sh가 설치 서비스를 다시 띄운다) 그 이미지의 DB 스키마
// 변경(검사 바꾸기·칸·표 추가)을 기존 DB에 적용한다(#1237). 전에는 설치 기록이 있으면 스키마를 적용하기 전에 끝나서, 새 코드가 새
// 값을 쓰면 옛 검사가 저장을 거부했다. 설치 입력은 다시 읽지 않는다(갱신은 설치 결정을 바꾸지 않는다, docs/install-limits-decision.md
// §6). DB 위치는 설치 때 쓴 실행 역할 DSN에서, 흐름 사용 여부는 설치 기록에 지문으로 고정된 대상 정책에서 읽는다.
func productUpdateInstalled(ctx context.Context, root, passwordFile string) error {
	config := filepath.Join(root, "config")
	host, name, workflow, err := productInstalledDatabase(filepath.Join(config, "installation.json"), filepath.Join(config, "runtime.dsn"))
	if err != nil {
		return err
	}
	password, err := readPrivateFile(passwordFile, 4096)
	if err != nil {
		return errors.New("database_password_unreadable")
	}
	defer clear(password)
	return productUpdateDatabase(ctx, productDSN(host, name, "postgres", strings.TrimSpace(string(password))), name, workflow)
}

// productInstalledDatabase는 설치 기록에서 DB 주소·이름과 흐름 사용 여부를 읽는다. 설치 기록이나 대상 정책 지문이 맞지 않거나, DSN이
// 설치가 만드는 모양(IP 주소 그대로, 관리 참조 이름)이 아니면 거부한다. 반환 오류는 고정 사유 코드라 DSN 내용이 오류로 새지 않는다.
func productInstalledDatabase(installationPath, runtimeDSNPath string) (host, name string, workflow bool, err error) {
	installation, _, err := readURLInstallation(installationPath)
	if err != nil || installation.Product == nil {
		return "", "", false, errors.New("installation_unreadable")
	}
	raw, pin, err := urlReadPin(installation.Product.TargetPolicy.File, 16<<10, false)
	defer clear(raw)
	var policy productTargetPolicy
	if err != nil || pin.digest != installation.Product.TargetPolicy.SHA256 || decodeLaunchJSON(raw, &policy) != nil {
		return "", "", false, errors.New("target_policy_unreadable")
	}
	dsn, err := readPrivateFile(runtimeDSNPath, 4096)
	if err != nil {
		return "", "", false, errors.New("runtime_dsn_unreadable")
	}
	defer clear(dsn)
	cfg, err := pgx.ParseConfig(string(dsn))
	if err != nil {
		return "", "", false, errors.New("runtime_dsn_invalid")
	}
	ip, err := netip.ParseAddr(cfg.Host)
	if err != nil || ip.String() != cfg.Host || !managementReference.MatchString(cfg.Database) {
		return "", "", false, errors.New("runtime_dsn_invalid")
	}
	return cfg.Host, cfg.Database, policy.Workflow != nil, nil
}

// productUpdateDatabase는 설치된 DB에 지금 이미지의 스키마를 관리자 연결로 다시 적용한다. 스키마 파일은 멱등이다(IF NOT EXISTS,
// 이름 붙인 검사의 DROP·ADD, CREATE OR REPLACE). 기존 진단 행을 보존하며 새 칸·표·검사를 적용한다. 바뀐 검사를 기존 행이
// 어기면 오류로 끝난다. 갱신은 멱등이라 원인을 고친 뒤 다시 돌리면 된다. 새 표에도 설치 때와 같은 권한을 다시 건다(GRANT는 멱등).
// 역할 생성·역할 비밀번호·관리자 비밀번호·E② Host 자격은 설치 때만 만들고 여기서는 건드리지 않는다.
//
// 기존 표의 검사를 바꾸는 스키마 변경은 CREATE TABLE 안의 검사만 고치면 기존 설치에 들어가지 않는다. 이름 붙인 DROP·ADD로 적어야
// 이 갱신이 옮긴다(db/remediation_followup_execution.sql의 entry_id 검사 참조).
func productUpdateDatabase(ctx context.Context, adminDSN, databaseName string, workflow bool) error {
	if !managementReference.MatchString(databaseName) {
		return errors.New("database_name_invalid")
	}
	admin, err := pgdb.Open(adminDSN)
	if err != nil {
		// pgdb.Open의 오류는 keyword 형식 DSN의 비밀번호를 포함할 수 있다.
		return errors.New("schema")
	}
	defer admin.Close()
	if err := productMigrateDatabase(ctx, admin, workflow); err != nil {
		return errors.New("migration")
	}
	if productGrantRoles(ctx, admin.DB, databaseName, workflow) != nil {
		return errors.New("grants")
	}
	return nil
}
