// Package recovery implements PostgreSQL recovery checks without importing the
// application or update manager. Database passwords never enter command lines.
package recovery

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type Table struct {
	Schema string `json:"schema"`
	Name   string `json:"name"`
	Rows   int64  `json:"rows"`
}

func tool(ctx context.Context, name, databaseURL string, args ...string) (*exec.Cmd, error) {
	u, err := url.Parse(databaseURL)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") || (u.Host == "" && u.Query().Get("host") == "") {
		return nil, errors.New("自动备份需要 postgres:// 或 postgresql:// 数据库连接地址")
	}
	// pgx can connect using environment credentials even when the DSN only
	// names the user. Give the backup tools the same password precedence.
	password := os.Getenv("PGPASSWORD")
	if u.User != nil {
		if value, set := u.User.Password(); set {
			password = value
		}
		u.User = url.User(u.User.Username())
	}
	query := u.Query()
	if query.Has("password") {
		password = query.Get("password")
		query.Del("password")
	}
	sslPassword := query.Get("sslpassword")
	query.Del("sslpassword")
	u.RawQuery = query.Encode()
	command := name
	prefix := []string{}
	if directory := os.Getenv("NEWPRESS_PG_TOOLS_DIR"); directory != "" {
		command = filepath.Join(directory, "bin", name)
		if _, err := os.Stat(filepath.Join(directory, "ld.so")); err == nil {
			prefix = []string{"--library-path", filepath.Join(directory, "lib"), command}
			command = filepath.Join(directory, "ld.so")
		}
	}
	arguments := append([]string{"--no-password", "--dbname", u.String()}, args...)
	if len(args) == 1 && args[0] == "--version" {
		arguments = args
	}
	cmd := exec.CommandContext(ctx, command, append(prefix, arguments...)...)
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if !strings.HasPrefix(strings.ToUpper(key), "PG") || strings.EqualFold(key, "PGPASSFILE") {
			cmd.Env = append(cmd.Env, entry)
		}
	}
	cmd.Env = append(cmd.Env, "PGPASSWORD="+password, "PGSSLPASSWORD="+sslPassword, "PGCONNECT_TIMEOUT=15")
	return cmd, nil
}

// Check is read-only and runs while the old site is still serving.
func Check(ctx context.Context, databaseURL string) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	conn, err := pgx.Connect(ctx, databaseURL)
	if err != nil {
		return errors.New("无法连接 PostgreSQL，自动备份尚未开始")
	}
	defer conn.Close(context.Background())
	var allowed bool
	var version int
	if err = conn.QueryRow(ctx, "SELECT rolcreatedb OR rolsuper, current_setting('server_version_num')::int FROM pg_roles WHERE rolname=current_user").Scan(&allowed, &version); err != nil || !allowed {
		return errors.New("自动恢复验证需要数据库账号具有 CREATEDB 权限；请在部署时授予此权限")
	}
	for _, name := range []string{"pg_dump", "pg_restore"} {
		cmd, err := tool(ctx, name, databaseURL, "--version")
		if err != nil {
			return err
		}
		output, err := cmd.Output()
		if err != nil {
			return fmt.Errorf("未找到可用的 %s；请安装 PostgreSQL 客户端，或部署包含备份工具的新版镜像", name)
		}
		match := regexp.MustCompile(`\(PostgreSQL\) (\d+)`).FindStringSubmatch(string(output))
		if len(match) != 2 {
			return fmt.Errorf("无法确认 %s 版本", name)
		}
		major, _ := strconv.Atoi(match[1])
		if major < version/10000 {
			return fmt.Errorf("%s 版本低于数据库版本，请升级 PostgreSQL 客户端", name)
		}
	}
	return nil
}

// Dump uses one exported snapshot for the archive and its row-count inventory.
func Dump(ctx context.Context, databaseURL, output string) ([]Table, error) {
	conn, err := pgx.Connect(ctx, databaseURL)
	if err != nil {
		return nil, errors.New("数据库备份连接失败")
	}
	defer conn.Close(context.Background())
	tx, err := conn.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, errors.New("无法创建数据库备份快照")
	}
	defer tx.Rollback(context.Background())
	var snapshot string
	if err = tx.QueryRow(ctx, "SELECT pg_export_snapshot()").Scan(&snapshot); err != nil {
		return nil, errors.New("无法导出数据库备份快照")
	}
	tables, err := inventory(ctx, tx)
	if err != nil {
		return nil, errors.New("无法核对数据库备份清单")
	}
	cmd, err := tool(ctx, "pg_dump", databaseURL, "--format=custom", "--no-owner", "--no-privileges", "--snapshot", snapshot, "--file", output)
	if err != nil {
		return nil, err
	}
	if err = cmd.Run(); err != nil {
		return nil, errors.New("PostgreSQL 备份失败，请检查数据库权限和备份磁盘空间")
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, errors.New("数据库备份快照未能完成")
	}
	return tables, nil
}

type querier interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
	QueryRow(context.Context, string, ...any) pgx.Row
}

func inventory(ctx context.Context, db querier) ([]Table, error) {
	// Match pg_dump's namespace selection, including its exclusion of other
	// sessions' temporary schemas. The underscore in "pg_" is literal.
	rows, err := db.Query(ctx, `
		SELECT n.nspname, c.relname
		FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE c.relkind IN ('r', 'p') AND n.nspname <> 'information_schema'
		  AND NOT starts_with(n.nspname, 'pg_')
		ORDER BY n.nspname, c.relname`)
	if err != nil {
		return nil, err
	}
	tables := []Table{}
	for rows.Next() {
		var t Table
		if err = rows.Scan(&t.Schema, &t.Name); err != nil {
			rows.Close()
			return nil, err
		}
		tables = append(tables, t)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	for i := range tables {
		if err = db.QueryRow(ctx, "SELECT count(*) FROM ONLY "+pgx.Identifier{tables[i].Schema, tables[i].Name}.Sanitize()).Scan(&tables[i].Rows); err != nil {
			return nil, err
		}
	}
	return tables, nil
}

// Verify restores to a newly-created database and always drops only that database.
// validate may open the recovered application, but must not start background jobs.
func Verify(ctx context.Context, databaseURL, archive string, expected []Table, validate func(string) error) (result error) {
	conn, err := pgx.Connect(ctx, databaseURL)
	if err != nil {
		return errors.New("无法连接数据库进行恢复验证")
	}
	defer conn.Close(context.Background())
	var nonce [16]byte
	if _, err = rand.Read(nonce[:]); err != nil {
		return err
	}
	name := "newpress_verify_" + hex.EncodeToString(nonce[:])
	var encoding, collate, ctype, provider, locale string
	if err = conn.QueryRow(ctx, `SELECT pg_encoding_to_char(d.encoding),COALESCE(d.datcollate,''),COALESCE(d.datctype,''),COALESCE(to_jsonb(d)->>'datlocprovider','c'),COALESCE(to_jsonb(d)->>'datlocale',to_jsonb(d)->>'daticulocale','') FROM pg_database d WHERE datname=current_database()`).Scan(&encoding, &collate, &ctype, &provider, &locale); err != nil {
		return errors.New("无法读取数据库编码和排序规则")
	}
	literal := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
	create := "CREATE DATABASE " + pgx.Identifier{name}.Sanitize() + " TEMPLATE template0 ENCODING " + literal(encoding)
	if collate != "" {
		create += " LC_COLLATE " + literal(collate)
	}
	if ctype != "" {
		create += " LC_CTYPE " + literal(ctype)
	}
	switch provider {
	case "i":
		create += " LOCALE_PROVIDER icu ICU_LOCALE " + literal(locale)
	case "b":
		create += " LOCALE_PROVIDER builtin BUILTIN_LOCALE " + literal(locale)
	case "c":
	default:
		return errors.New("数据库排序规则不受恢复验证支持")
	}
	if _, err = conn.Exec(ctx, create); err != nil {
		return errors.New("无法创建恢复验证数据库，请检查 CREATEDB 权限和数据库磁盘空间")
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		// Use a fresh connection if cancellation has closed the original one.
		clean, err := pgx.Connect(cleanup, databaseURL)
		if err == nil {
			defer clean.Close(context.Background())
			_, err = clean.Exec(cleanup, "DROP DATABASE "+pgx.Identifier{name}.Sanitize()+" WITH (FORCE)")
		}
		if err != nil {
			result = errors.Join(result, fmt.Errorf("恢复验证库 %s 清理失败，请检查数据库连接后删除该临时库", name))
		}
	}()
	u, err := url.Parse(databaseURL)
	if err != nil {
		return errors.New("无效数据库地址")
	}
	u.Path = "/" + name
	u.RawPath = ""
	q := u.Query()
	q.Del("dbname")
	q.Del("database")
	u.RawQuery = q.Encode()
	cmd, err := tool(ctx, "pg_restore", u.String(), "--single-transaction", "--exit-on-error", "--no-owner", "--no-privileges", archive)
	if err != nil {
		return err
	}
	if err = cmd.Run(); err != nil {
		return errors.New("PostgreSQL 备份试恢复失败，已停止升级")
	}
	restored, err := pgx.Connect(ctx, u.String())
	if err != nil {
		return errors.New("无法读取恢复验证数据库")
	}
	actual, err := inventory(ctx, restored)
	restored.Close(context.Background())
	if err != nil || len(actual) != len(expected) {
		return errors.New("恢复后的数据库表清单不一致")
	}
	for i := range expected {
		if actual[i] != expected[i] {
			return errors.New("恢复后的数据库记录数量不一致")
		}
	}
	if validate != nil {
		return validate(u.String())
	}
	return nil
}
