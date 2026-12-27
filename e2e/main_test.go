package e2e_test

import (
	"context"
	"log"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/minguu42/harmattan/internal/api"
	"github.com/minguu42/harmattan/internal/atel"
	"github.com/minguu42/harmattan/internal/database/databasetest"
	"github.com/minguu42/harmattan/internal/lib/clock"
	"github.com/minguu42/harmattan/internal/lib/errtrace"
	"github.com/minguu42/harmattan/internal/lib/idgen"
)

const (
	fixedID = "GENERATED-ID-0000000000001"
	// token はクレームが以下の値のテスト用IDトークン
	// sub = "USER-000000000000000000001", exp = "2025-01-01 01:00:00 JST", iat = "2025-01-01 00:00:00 JST"
	token = "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJzdWIiOiJVU0VSLTAwMDAwMDAwMDAwMDAwMDAwMDAwMSIsImV4cCI6MTczNTY2MDgwMCwiaWF0IjoxNzM1NjU3MjAwfQ.Y2TZhCwHr6OosG7YM3nKObz6mDD0k6EpVrxELF7eFi8"
)

var (
	ts  *httptest.Server
	tdb *databasetest.Client
)

func init() {
	var err error
	time.Local, err = time.LoadLocation("Asia/Tokyo")
	if err != nil {
		log.Fatalf("failed to load location: %v", err)
	}
	atel.SetLogger(atel.New(os.Stdout, slog.LevelError, false))
}

func TestMain(m *testing.M) {
	if err := run(m); err != nil {
		log.Fatalf("%+v", err)
	}
}

// run はテスト環境を構築してテストを実行する
// log.Fatalfはdeferを実行せずに終了するため、初期化に失敗した場合も後始末できるようにTestMainから分離している
func run(m *testing.M) error {
	ctx := context.Background()

	var err error
	tdb, err = databasetest.NewClient(ctx, "harmattan_test")
	if err != nil {
		return errtrace.Wrap(err)
	}
	defer atel.Capture(ctx, "Failed to close test database client")(tdb.Close)

	f, err := api.NewFactory(ctx, &api.Config{
		IDTokenSecret:     "cIZ15duBB4CjZNxD6CH8jBgc5sP5Ch7G",
		IDTokenExpiration: 1 * time.Hour,
		DBHost:            tdb.DSN.Host,
		DBPort:            tdb.DSN.Port,
		DBDatabase:        tdb.DSN.Database,
		DBUser:            tdb.DSN.User,
		DBPassword:        tdb.DSN.Password,
	})
	if err != nil {
		return errtrace.Wrap(err)
	}
	defer atel.Capture(ctx, "Failed to close factory")(f.Close)

	h, err := api.NewHandler(f, "xxxxxxx", []string{"http://localhost:5173"})
	if err != nil {
		return errtrace.Wrap(err)
	}

	now := time.Date(2025, 1, 1, 0, 10, 0, 0, time.Local)
	ts = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := clock.WithFixedNow(r.Context(), now)
		ctx = idgen.WithFixedULID(ctx, fixedID)
		h.ServeHTTP(w, r.WithContext(ctx))
	}))
	defer ts.Close()

	m.Run()
	return nil
}
