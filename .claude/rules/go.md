---
paths:
  - "**/*.go"
---

# Go バックエンド規約

## アーキテクチャ

- **レイヤー構造**: Handler → Usecase → Database/Domain
  - `internal/api/handler`: OpenAPI仕様に基づくHTTPハンドラー
  - `internal/api/usecase`: ビジネスロジック層
  - `internal/database`: GORMを使用したデータアクセス層
  - `internal/domain`: Harmattanのメンタルモデルを素直に表現するドメインモデル
- **OpenAPI駆動**: `doc/openapi.yaml`から`ogen`により`internal/api/openapi`配下のコードを生成
- **認証**: JWT (internal/auth)
- **ログ**: 構造化ログ (internal/atel)

## コマンド

- `go generate ./...`: OpenAPIやstringerでコードを生成する
- `go tool goimports -w . && go fix ./...`: コードを整形する
- `go build ./...`: ビルドできるか確認する
- `go build -o /dev/null ./cmd/api`: 特定のパッケージがビルドできるか確認する（`-o /dev/null`でバイナリは生成しない）
- `go vet ./... && go tool staticcheck ./...`: 静的解析を実行する
- `go test -shuffle=on ./...`: テストを実行する
- `go test -shuffle=on ./internal/api/handler`: 特定のパッケージのテストを実行する
- `go test -shuffle=on ./internal/api/handler -run TestHandlerName`: 特定のテストを実行する
- `go test ./e2e -update`: 実際のテスト結果でE2Eテストのgoldenファイルを更新する

## エラー処理規約

- エラー処理は`errors`、`fmt`、`internal/lib/errtrace`、`internal/atel`パッケージで行う。
- 固定メッセージのエラーを生成する場合は`errors.New`関数を使う。
- 動的な値を含むメッセージのエラーを生成する場合は`fmt.Errorf`関数を使う。
  - `fmt.Errorf`関数の`%w`動詞は使用しない。
- 関数が`error`を返す場合は`errtrace.Wrap`関数でラップする（例：`errtrace.Wrap(err)`、`errtrace.Wrap(errors.New("some error"))`）。
  - `errtrace.Wrap`はエラーを2重でラップしないため、呼び出し元で常に`Wrap`関数を呼び出しても問題ない。
- `defer`で遅延された関数の失敗時に警告ログを出す場合は`atel.Capture`関数を使用する（例：`defer atel.Capture(ctx, "Failed to close file")(f.Close)`）。
- アプリケーション固有のエラーは`apierror`パッケージに`Error`型の値を返す関数として定義する。
- アプリケーション固有のエラーを生成する関数を呼び出すのは`api`、`handler`、`usecase`パッケージのみとする。
  - `domain`や`database`などの他のパッケージで必要な場合はそのパッケージ独自のエラー（`database.ErrNotFound`など）を返す。

## テスト規約

- HTTPのテストは`net/http/httptest`と`assert`で直接書く。
- テストでの列挙型の扱い
  - 値が意味を持つ列挙型は値のリテラルを使用する（例: `Color: "blue"` not `Color: domain.ProjectColorBlue`）。
  - `iota`など値が意味を持たない列挙型は定数を使用する。
- テストデータの作成時刻や更新時刻はIDの末尾数字に合わせて秒をずらす（例: `user01`→1秒、`project03`→3秒）。
- テストデータのIDは`"project01"`のように2桁連番、存在しないIDは`"project99"`のように`99`を使う。
- テストケース名は簡潔にし、単語は`_`で繋ぐ。
- テストはすべて`_test`接尾辞の外部テストパッケージ（`package handler_test`など）に置く。
  - 非公開の関数や値をテストする場合は`export_test.go`（`package handler`など内部パッケージ）でエクスポートしてから外部テストパッケージで参照する。
- テーブルテストの構造体は`name string`フィールドでサブテスト名を持たせ、`t.Run(tt.name, ...)`で実行する。
  - 期待値がゼロ値（`nil`など）の場合はそのフィールドを記載しない。
- `t.Parallel()`の呼び出しの後は1行空ける。

### E2Eテスト

- `e2e/testdata/<resource>/<OperationID>_<testcase_name>.txtar`に1ケース1ファイルで置く。
  - `<resource>`は`doc/openapi.yaml`の`tags`の値とする。
  - 特定のオペレーションに属さないケースは`e2e/testdata/_general/<testcase_name>.txtar`に置く。
- `request`と`response.golden`は必須とし、`setup.sql`と`db.golden`は必要な場合のみ書く。
- 新規ケースは`response.golden`を空、`db.golden`を`> <クエリ>`の行だけにして書き、`-update`で実測値を埋める。

## 開発ノート

### Code Generation
- `internal/api/openapi`のコードは自動生成のため直接編集不可
- OpenAPI仕様を変更した場合は`go generate ./internal/api/...`を実行

### Environment Variables
- APIサーバーの環境変数は`internal/api/config.go`で`env.Load[api.Config]()`により読み込み
- ローカル開発時は`cmd/api/.env`ファイルを使用
