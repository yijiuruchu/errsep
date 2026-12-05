# errsep

分离式错误处理代码生成器 —— 把 Go 代码里重复的 `if err != nil` 从业务代码中抽离，交给独立的包统一处理，减少 main.go 的冗余。

类似 protoc 的 codegen 模式：输入一份含占位符的 Go 源码，自动生成错误处理包并改写业务代码。

## 它能解决什么

Go 的惯用错误处理是这样写的：

```go
db, err := sql.Open("mysql", dsn)
if err != nil {
    log.Fatal(err)
}
if err := db.Ping(); err != nil {
    log.Fatal(err)
}
```

当一段初始化代码里塞满十几处 `if err != nil` 时，业务逻辑被错误处理淹没，可读性直线下降。

errsep 的思路是：**用一个占位符变量 `ErrSep` 标记"这里会出错"**，工具自动把错误处理抽到独立包：

```go
// 改写前（你的源码里写占位符）
db, ErrSep = sql.Open("mysql", dsn)
ErrSep = db.Ping()
```

```go
// 改写后（工具自动生成）
db = de.ErrSep01(sql.Open("mysql", dsn))
de.ErrSep02(db.Ping())
```

错误怎么处理（记日志 / panic / 上报 / 忽略），全在 `errsep/errsep.go` 里按站点逐个自定义，业务代码保持干净。

## 安装

```bash
# 方式一：直接远程安装（推荐）
go install github.com/yijiuruchu/errsep@latest

# 方式二：克隆后本地安装
git clone https://github.com/yijiuruchu/errsep.git
cd errsep
go install .
```

之后直接使用 `errsep` 命令（装在 `$GOPATH/bin` 下）。

## 用法

接受文件或目录位置参数，类似 protoc：

```bash
# 处理单个文件
errsep main.go

# 递归处理整个目录（自动跳过 _test.go 和生成的 errsep 目录）
errsep ./src

# 一次处理多个文件
errsep book/book.go author/author.go
```

### 选项

| 选项 | 说明 | 默认 |
|------|------|------|
| `-width N` | 处理函数编号宽度（`ErrSep01` / `ErrSep001`） | `2` |
| `-vars "..."` | 占位符变量名与默认策略，逗号分隔 | `ErrSep=log` |
| `-dry-run` | 只打印将要做什么，不写任何文件 | `false` |

### 多占位符多策略

同一个文件里可以同时使用"记录并继续"和"致命错误直接 panic"两种策略：

```bash
errsep main.go -vars "ErrSep=log,ErrSepFatal=panic"
```

```go
ErrSep      = db.Ping()   // 记日志后继续
ErrSepFatal = mustOpen()  // 出错直接 panic，不吞错
```

## 快速开始

假设你的 `main.go` 这样写：

```go
package main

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
```

运行：

```bash
errsep main.go
```

工具会：

1. 生成 `errsep/errsep.go`（错误处理包）；
2. 把 `main.go` 改写成干净的业务代码，并保留 `main.go.bak` 备份。

改写后的 `main.go`：

```go
package main

import (
    "database/sql"

    de "example.com/yourproject/errsep" // 替换成你自己的 module 名 + /errsep
    _ "github.com/go-sql-driver/mysql"
)

var db *sql.DB

func initMySQL() (err error) {
    dsn := "root:pw@tcp(127.0.0.1:3306)/test"
    db = de.ErrSep01(sql.Open("mysql", dsn))
    db.SetMaxOpenConns(20)
    de.ErrSep02(db.Ping())
    return nil
}

func main() {
    de.ErrSep03(initMySQL())
    defer func() { de.ErrSep04(db.Close()) }()
}
```

## 改写规则

| 源码写法 | 改写结果 | 处理函数签名 |
|----------|----------|--------------|
| `ErrSep = f()` | `de.ErrSepNN(f())` | `func ErrSepNN(err error)` |
| `db, ErrSep = f()` | `db = de.ErrSepNN(f())` | `func ErrSepNN[T any](v T, err error) T` |
| `a, ErrSep, b = x, y, z` | `a, b = x, z; de.ErrSepNN(y)` | `func ErrSepNN(err error)` |

多返回值场景用泛型函数"接住"其它返回值，错误在函数内部处理。

## 重要说明：错误会不会被吞掉？

Go 没有异常机制，**无返回值的调用无法把 error 交给上层**。因此：

- **默认策略（log）**：错误被记录后程序继续，相当于"吞错"。适合初始化、关闭等"失败也无所谓"的场合。
- **panic 策略**：出错直接 panic，不吞错。适合"失败就该终止"的场合，上层可 `recover` 转成 error。
- **需要向上传播错误**：工具做不到"既保留单行写法又传播错误"，此时请手写惯用的 `if err := f(); err != nil { return err }`。

**嵌套 `err`（`if err := ...; err != nil` + `%w` 包装 + 清理动作）无法被自动化改写**，只能手工封装成语义化的命名函数。工具只处理"可安全拆分"的赋值场景，遇到判断不了的情况会打印警告并跳过，绝不破坏你的代码。

## 设计特点

- **自包含的处理函数**：不经过共享出口，每个函数体可独立改成上报、包装、panic、忽略，互不影响。
- **追加式、幂等**：重复运行不会重复生成，编号不漂移；已自定义过的函数体不会被覆盖。
- **兼容旧版本**：能识别并迁移 06 及更早版本生成的目录和 `Handle` 依赖。
- **原子写入 + 自动备份**：改写前备份 `main.go.bak`，写文件用临时文件 + rename，中断不损坏。

## 测试

```bash
go test ./...
```

测试覆盖：多返回值泛型改写、幂等性、嵌套 `err` 守卫、`-width`、`-dry-run`、`-vars` 多策略、非 main 包跳过等核心场景。

## 代码结构

```
errsep/
├── main.go      # 入口、配置解析、主流程 run
├── scan.go      # 路径定位、文件/目录扫描、module 前缀推导
├── rewrite.go   # AST 改写核心（两阶段 plan + rewrite）
├── handler.go   # 处理函数文件的读写
├── import.go    # import 规范化
├── main_test.go # 核心场景单元测试
├── go.mod
├── LICENSE
└── README.md
```

## License

[MIT](./LICENSE)
