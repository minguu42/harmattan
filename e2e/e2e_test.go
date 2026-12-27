package e2e_test

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/stretchr/testify/require"
	"golang.org/x/tools/txtar"
)

var update = flag.Bool("update", false, "実際のテスト結果でtxtarファイルのgoldenファイルを更新する")

// TestE2E はtestdataディレクトリ配下のtxtarファイルをE2Eテストとして実行する
// 各テストケースはtestdata/<resource>/<OperationID>_<testcase_name>.txtarに配置する
// 特定のオペレーションに属さないテストケースはtestdata/_general/<testcase_name>.txtarに配置する
// 各テストケースは全テーブルを空にしてから実行する
// `go test ./e2e -update`コマンドで実際のテスト結果からgoldenファイルを一括で更新できる
func TestE2E(t *testing.T) {
	paths, err := filepath.Glob("testdata/*/*.txtar")
	require.NoError(t, err)
	require.NotEmpty(t, paths)

	for _, path := range paths {
		name := strings.TrimSuffix(strings.TrimPrefix(path, "testdata/"), ".txtar")
		t.Run(name, func(t *testing.T) {
			runTestCase(t, path)
		})
	}
}

func runTestCase(t *testing.T, path string) {
	t.Helper()

	archive, err := txtar.ParseFile(path)
	require.NoError(t, err)

	files := make(map[string]string, len(archive.Files))
	for _, f := range archive.Files {
		require.Contains(t, []string{"setup.sql", "request", "response.golden", "db.golden"}, f.Name, "unknown section")
		require.NotContains(t, files, f.Name, "duplicate section")
		files[f.Name] = string(f.Data)
	}
	require.Contains(t, files, "request")
	require.Contains(t, files, "response.golden")

	require.NoError(t, tdb.DeleteAll(t.Context()))
	if setup, ok := files["setup.sql"]; ok {
		require.NoError(t, tdb.Exec(t.Context(), setup))
	}

	resp, err := ts.Client().Do(parseRequest(t, files["request"]))
	require.NoError(t, err)
	defer resp.Body.Close()

	got := map[string]string{"response.golden": dumpResponse(t, resp)}
	if golden, ok := files["db.golden"]; ok {
		got["db.golden"] = dumpDB(t, golden)
	}

	if *update {
		updateGolden(t, path, archive, got)
		return
	}
	for name, g := range got {
		if diff := cmp.Diff(strings.TrimSpace(g), strings.TrimSpace(files[name])); diff != "" {
			t.Errorf("%s mismatch (-got +want):\n%s", name, diff)
		}
	}
}

func parseRequest(t *testing.T, text string) *http.Request {
	t.Helper()

	head, body, _ := strings.Cut(strings.ReplaceAll(text, "${TOKEN}", token), "\n\n")
	lines := strings.Split(strings.TrimSpace(head), "\n")
	method, path, ok := strings.Cut(lines[0], " ")
	require.True(t, ok, `request file must start with a "<method> <path>" line`)

	req, err := http.NewRequestWithContext(t.Context(), method, ts.URL+path, strings.NewReader(body))
	require.NoError(t, err)
	for _, line := range lines[1:] {
		key, value, ok := strings.Cut(line, ":")
		require.True(t, ok, "invalid header line: %q", line)
		req.Header.Set(strings.TrimSpace(key), strings.TrimSpace(value))
	}
	return req
}

// dumpResponse はレスポンスの実測値からresponse.goldenの内容を生成する
// ヘッダはすべてダンプして検証する
// ただし、実行ごとに値が変わるDateとボディの検証と重複するContent-Lengthは除外する
func dumpResponse(t *testing.T, resp *http.Response) string {
	t.Helper()

	var b bytes.Buffer
	fmt.Fprintf(&b, "%d\n", resp.StatusCode)
	for _, name := range slices.Sorted(maps.Keys(resp.Header)) {
		if name == "Date" || name == "Content-Length" {
			continue
		}
		for _, value := range resp.Header[name] {
			fmt.Fprintf(&b, "%s: %s\n", name, value)
		}
	}

	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	if len(body) > 0 {
		b.WriteString("\n")
		require.NoError(t, json.Indent(&b, body, "", "  "), "response body: %s", body)
	}
	return b.String()
}

// dumpDB はdb.goldenに書かれた各クエリ（`> `で始まる行）を実行し、実測値からdb.goldenの内容を生成する
func dumpDB(t *testing.T, golden string) string {
	t.Helper()

	var b strings.Builder
	for line := range strings.Lines(golden) {
		query, ok := strings.CutPrefix(strings.TrimSpace(line), "> ")
		if !ok {
			continue
		}
		result, err := tdb.DumpQueryResult(t.Context(), query)
		require.NoError(t, err)
		fmt.Fprintf(&b, "> %s\n%s", query, result)
	}
	return b.String()
}

func updateGolden(t *testing.T, path string, archive *txtar.Archive, got map[string]string) {
	t.Helper()

	for i, f := range archive.Files {
		g, ok := got[f.Name]
		if !ok {
			continue
		}
		data := strings.TrimSpace(g) + "\n"
		if i < len(archive.Files)-1 {
			data += "\n" // 次のファイルとの間に空行を入れる
		}
		archive.Files[i].Data = []byte(data)
	}
	require.NoError(t, os.WriteFile(path, txtar.Format(archive), 0o644))
}
