package databasetest

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"
	"time"

	"github.com/minguu42/harmattan/internal/atel"
	"github.com/minguu42/harmattan/internal/database"
	"github.com/minguu42/harmattan/internal/lib/errtrace"
	"github.com/minguu42/harmattan/internal/lib/retry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

type Client struct {
	container *testcontainers.DockerContainer
	db        *sql.DB
	gormDB    *gorm.DB
	DSN       database.DSN
}

func NewClient(ctx context.Context, databaseName string) (*Client, error) {
	user := "harmattan"
	password := "R2b87Yy6owa5Jxo7EkR8"
	container, err := testcontainers.Run(ctx, "mysql:8.0.42",
		testcontainers.WithEnv(map[string]string{
			"MYSQL_DATABASE":      databaseName,
			"MYSQL_USER":          user,
			"MYSQL_PASSWORD":      password,
			"MYSQL_ROOT_PASSWORD": password,
		}),
		testcontainers.WithExposedPorts("3306/tcp"),
		testcontainers.WithWaitStrategy(wait.ForListeningPort("3306/tcp")),
	)
	if err != nil {
		return nil, errtrace.Wrap(err)
	}

	portNet, err := container.MappedPort(ctx, "3306/tcp")
	if err != nil {
		return nil, errtrace.Wrap(err)
	}

	dsn := database.DSN{
		Host:     "localhost",
		Port:     int(portNet.Num()),
		Database: databaseName,
		User:     user,
		Password: password,
	}
	// 外部キーの順序を気にせずにテストデータを操作できるように、全接続で外部キー制約を無効化する
	db, err := sql.Open("mysql", dsn.String()+"&multiStatements=true&foreign_key_checks=0")
	if err != nil {
		return nil, errtrace.Wrap(err)
	}

	// 環境によってはコンテナの立ち上がりに時間を要するため、1分間はリトライする
	ping := func() error { return db.PingContext(ctx) }
	if err := retry.Fixed(ctx, 61, time.Second, ping); err != nil {
		return nil, errtrace.Wrap(err)
	}

	if err := applySchema(ctx, db); err != nil {
		return nil, errtrace.Wrap(err)
	}

	gormDB, err := gorm.Open(mysql.New(mysql.Config{Conn: db}), &gorm.Config{})
	if err != nil {
		return nil, errtrace.Wrap(err)
	}
	return &Client{
		container: container,
		db:        db,
		gormDB:    gormDB,
		DSN:       dsn,
	}, nil
}

func applySchema(ctx context.Context, db *sql.DB) error {
	_, f, _, _ := runtime.Caller(0)
	schema, err := os.ReadFile(filepath.Join(filepath.Dir(f), "..", "..", "..", "infra", "mysql", "schema.sql"))
	if err != nil {
		return errtrace.Wrap(err)
	}
	if _, err := db.ExecContext(ctx, string(schema)); err != nil {
		return errtrace.Wrap(err)
	}
	return nil
}

func (c *Client) Close() error {
	dbErr := c.db.Close()
	containerErr := testcontainers.TerminateContainer(c.container)
	return errtrace.Wrap(errors.Join(dbErr, containerErr))
}

func (c *Client) Exec(ctx context.Context, query string) error {
	_, err := c.db.ExecContext(ctx, query)
	return errtrace.Wrap(err)
}

func (c *Client) DeleteAndInsert(ctx context.Context, tableRows []any) error {
	for _, rows := range tableRows {
		stmt := &gorm.Statement{DB: c.gormDB}
		if err := stmt.Parse(rows); err != nil {
			return errtrace.Wrap(err)
		}
		table := stmt.Schema.Table

		if _, err := c.db.ExecContext(ctx, fmt.Sprintf("delete from %s", table)); err != nil {
			return errtrace.Wrap(err)
		}

		if rv := reflect.ValueOf(rows); rv.Len() == 0 {
			continue
		}
		if err := c.gormDB.WithContext(ctx).Table(table).Create(rows).Error; err != nil {
			return errtrace.Wrap(err)
		}
	}
	return nil
}

// DeleteAll は全テーブルのレコードを削除する
// 少量のレコードではDDLのtruncateよりも高速なため、deleteを使用する
func (c *Client) DeleteAll(ctx context.Context) error {
	rows, err := c.db.QueryContext(ctx, "select table_name from information_schema.tables where table_schema = ?", c.DSN.Database)
	if err != nil {
		return errtrace.Wrap(err)
	}
	defer atel.Capture(ctx, "Failed to close rows")(rows.Close)

	var tables []string
	for rows.Next() {
		var table string
		if err := rows.Scan(&table); err != nil {
			return errtrace.Wrap(err)
		}
		tables = append(tables, table)
	}
	if err := rows.Err(); err != nil {
		return errtrace.Wrap(err)
	}

	for _, table := range tables {
		if _, err := c.db.ExecContext(ctx, fmt.Sprintf("delete from %s", table)); err != nil {
			return errtrace.Wrap(err, slog.String("table", table))
		}
	}
	return nil
}

func (c *Client) Assert(t *testing.T, data []any) {
	t.Helper()

	for _, want := range data {
		rv := reflect.ValueOf(want)
		if rv.Kind() != reflect.Slice {
			t.Fatalf("want slice type, got: %T", want)
		}

		gotPointer := reflect.New(reflect.SliceOf(rv.Type().Elem())).Interface()
		err := c.gormDB.Find(gotPointer).Error
		require.NoError(t, err)

		got := reflect.ValueOf(gotPointer).Elem().Interface()
		assert.ElementsMatch(t, want, got)
	}
}

func (c *Client) DumpQueryResult(ctx context.Context, query string) (string, error) {
	rows, err := c.db.QueryContext(ctx, query)
	if err != nil {
		return "", errtrace.Wrap(err)
	}
	defer atel.Capture(ctx, "Failed to close rows")(rows.Close)

	columns, err := rows.Columns()
	if err != nil {
		return "", errtrace.Wrap(err)
	}

	// 結果が0件の場合にnullではなく[]と出力されるように空スライスで初期化する
	records := []record{}
	for rows.Next() {
		values := make([]any, len(columns))
		pointers := make([]any, len(columns))
		for i := range values {
			pointers[i] = &values[i]
		}
		if err := rows.Scan(pointers...); err != nil {
			return "", errtrace.Wrap(err)
		}

		for i, v := range values {
			if b, ok := v.([]byte); ok {
				values[i] = string(b)
			}
		}
		records = append(records, record{columns: columns, values: values})
	}
	if rows.Err() != nil {
		return "", errtrace.Wrap(rows.Err())
	}

	// HTMLエスケープを無効化するために json.NewEncoder を使う
	var b bytes.Buffer
	encoder := json.NewEncoder(&b)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(records); err != nil {
		return "", errtrace.Wrap(err)
	}
	return b.String(), nil
}
