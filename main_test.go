package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestMain 静默工具的 stdout/stderr 输出，避免污染测试结果展示。
func TestMain(m *testing.M) {
	outW = io.Discard
	errW = io.Discard
	os.Exit(m.Run())
}

// ---------------------------------------------------------------- 测试辅助

// setupModule 在临时目录里搭一个最小可用的 Go module 和一个目标 main.go。
// 返回临时目录和 main.go 的路径。mainSrc 会写进 main.go。
func setupModule(t *testing.T, mainSrc string) (dir, mainPath string) {
	t.Helper()
	dir = t.TempDir()

	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module testproj\n\ngo 1.22\n"), 0o644); err != nil {
		t.Fatalf("写 go.mod 失败: %v", err)
	}
	mainPath = filepath.Join(dir, "main.go")
	if err := os.WriteFile(mainPath, []byte(mainSrc), 0o644); err != nil {
		t.Fatalf("写 main.go 失败: %v", err)
	}
	return dir, mainPath
}

// readFile 读文件，失败则 Fatal。
func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读 %s 失败: %v", path, err)
	}
	return string(b)
}

// 占位符基础源码：覆盖单返回值、多返回值（泛型）、普通语句三种形态。
const baseMainSrc = `package main

import (
	"database/sql"
	_ "github.com/go-sql-driver/mysql"
)

var db *sql.DB
var ErrSep error

func initMySQL() (err error) {
	dsn := "root:pw@tcp(127.0.0.1:3306)/test"
	db, ErrSep = sql.Open("mysql", dsn)
	db.SetMaxOpenConns(20)
	ErrSep = db.Ping()
	return nil
}

func main() {
	ErrSep = initMySQL()
	defer func() { ErrSep = db.Close() }()
}
`

// ---------------------------------------------------------------- 测试

// TestMultiReturnGeneric 验证多返回值场景用泛型函数接住 db，且编号连续。
func TestMultiReturnGeneric(t *testing.T) {
	_, mainPath := setupModule(t, baseMainSrc)
	if err := run(options{MainFile: mainPath}); err != nil {
		t.Fatalf("run 失败: %v", err)
	}

	got := readFile(t, mainPath)
	// db, ErrSep = sql.Open(...) 应变成 db = de.ErrSep01(sql.Open(...))
	if !strings.Contains(got, "db = de.ErrSep01(sql.Open") {
		t.Errorf("多返回值未被泛型函数接住，改写结果:\n%s", got)
	}
	// ErrSep = db.Ping() 应变成 de.ErrSep02(db.Ping())
	if !strings.Contains(got, "de.ErrSep02(db.Ping())") {
		t.Errorf("单返回值未正确改写:\n%s", got)
	}

	// handler 文件应包含泛型 ErrSep01 和普通 ErrSep02
	handler := readFile(t, filepath.Join(filepath.Dir(mainPath), "errsep", "errsep.go"))
	if !strings.Contains(handler, "func ErrSep01[T any](v T, err error) T") {
		t.Errorf("缺少泛型处理函数 ErrSep01:\n%s", handler)
	}
	if !strings.Contains(handler, "func ErrSep02(err error)") {
		t.Errorf("缺少普通处理函数 ErrSep02:\n%s", handler)
	}
}

// TestIdempotent 验证重复运行是幂等的：第二次运行不产生新编号、不破坏已有内容。
func TestIdempotent(t *testing.T) {
	_, mainPath := setupModule(t, baseMainSrc)
	if err := run(options{MainFile: mainPath}); err != nil {
		t.Fatalf("第一次 run 失败: %v", err)
	}
	first := readFile(t, mainPath)
	handlerPath := filepath.Join(filepath.Dir(mainPath), "errsep", "errsep.go")
	firstHandler := readFile(t, handlerPath)

	// 第二次运行
	if err := run(options{MainFile: mainPath}); err != nil {
		t.Fatalf("第二次 run 失败: %v", err)
	}
	second := readFile(t, mainPath)
	secondHandler := readFile(t, handlerPath)

	if first != second {
		t.Errorf("main.go 幂等失败：第二次运行改变了内容")
	}
	if firstHandler != secondHandler {
		t.Errorf("handler 文件幂等失败：第二次运行改变了内容")
	}
}

// TestNestedErrGuard 验证嵌套 err（if err := ...; err != nil 且条件里读占位符）会被跳过，不被改写。
func TestNestedErrGuard(t *testing.T) {
	src := `package main

var ErrSep error

func f() error { return nil }

func main() {
	if ErrSep = f(); ErrSep != nil {
		return
	}
}
`
	_, mainPath := setupModule(t, src)
	if err := run(options{MainFile: mainPath}); err != nil {
		t.Fatalf("run 失败: %v", err)
	}

	got := readFile(t, mainPath)
	// init 里赋值且条件中读取，工具应跳过，保持原样
	if !strings.Contains(got, "if ErrSep = f(); ErrSep != nil") {
		t.Errorf("嵌套 err 守卫被错误改写:\n%s", got)
	}
}

// TestWidthOption 验证 -width 参数改变编号宽度。
func TestWidthOption(t *testing.T) {
	_, mainPath := setupModule(t, baseMainSrc)
	if err := run(options{MainFile: mainPath, Width: 3}); err != nil {
		t.Fatalf("run 失败: %v", err)
	}

	got := readFile(t, mainPath)
	if !strings.Contains(got, "de.ErrSep001(") {
		t.Errorf("-width 3 未生效，期待 ErrSep001，实际:\n%s", got)
	}
	if strings.Contains(got, "ErrSep0011") {
		t.Errorf("编号宽度异常:\n%s", got)
	}
}

// TestDryRun 验证 -dry-run 不写任何文件。
func TestDryRun(t *testing.T) {
	dir, mainPath := setupModule(t, baseMainSrc)
	orig := readFile(t, mainPath)

	if err := run(options{MainFile: mainPath, DryRun: true}); err != nil {
		t.Fatalf("run 失败: %v", err)
	}

	// main.go 应保持原样
	if got := readFile(t, mainPath); got != orig {
		t.Errorf("-dry-run 改写了 main.go")
	}
	// errsep 目录不应被创建
	if _, err := os.Stat(filepath.Join(dir, "errsep")); !os.IsNotExist(err) {
		t.Errorf("-dry-run 创建了 errsep 目录")
	}
}

// TestVarsPolicy 验证 -vars 支持多占位符多策略（log / panic）。
func TestVarsPolicy(t *testing.T) {
	src := `package main

import "fmt"

var ErrSep error
var ErrSepFatal error

func main() {
	ErrSep = fmt.Errorf("warn")
	ErrSepFatal = fmt.Errorf("fatal")
}
`
	_, mainPath := setupModule(t, src)
	if err := run(options{MainFile: mainPath, Vars: "ErrSep=log,ErrSepFatal=panic"}); err != nil {
		t.Fatalf("run 失败: %v", err)
	}

	handler := readFile(t, filepath.Join(filepath.Dir(mainPath), "errsep", "errsep.go"))
	// log 策略的函数体里有 log.Printf
	if !strings.Contains(handler, "log.Printf") {
		t.Errorf("log 策略缺少 log.Printf:\n%s", handler)
	}
	// panic 策略的函数体里有 panic(err)
	if !strings.Contains(handler, "panic(err)") {
		t.Errorf("panic 策略缺少 panic:\n%s", handler)
	}
}

// TestNonMainPackageSkipped 验证非 package main 的文件被跳过。
func TestNonMainPackageSkipped(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module testproj\n\ngo 1.22\n"), 0o644); err != nil {
		t.Fatalf("写 go.mod 失败: %v", err)
	}
	lib := filepath.Join(dir, "lib.go")
	if err := os.WriteFile(lib, []byte("package lib\n\nvar ErrSep error\n"), 0o644); err != nil {
		t.Fatalf("写 lib.go 失败: %v", err)
	}

	if err := run(options{MainFile: lib}); err != nil {
		t.Fatalf("run 失败: %v", err)
	}
	// 非 main 包不应产生 errsep 目录
	if _, err := os.Stat(filepath.Join(dir, "errsep")); !os.IsNotExist(err) {
		t.Errorf("非 main 包被错误处理，产生了 errsep 目录")
	}
}
