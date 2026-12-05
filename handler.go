package main

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strings"
)

// handlerText 生成单个处理函数。每个函数自带默认实现，不经过任何共享出口，
// 需要不同行为时直接改对应函数的函数体即可。
func handlerText(s site) string {
	if s.IsMulti {
		if s.Policy == "panic" {
			return fmt.Sprintf("func %s[T any](v T, err error) T {\n\tif err != nil {\n\t\tpanic(err) // TODO: 按站点自定义\n\t}\n\treturn v\n}\n", s.Name)
		}
		return fmt.Sprintf("func %s[T any](v T, err error) T {\n\tif err != nil {\n\t\tlog.Printf(\"error: %%v\", err) // TODO: 按站点自定义\n\t}\n\treturn v\n}\n", s.Name)
	}
	if s.Policy == "panic" {
		return fmt.Sprintf("func %s(err error) {\n\tif err != nil {\n\t\tpanic(err) // TODO: 按站点自定义\n\t}\n}\n", s.Name)
	}
	return fmt.Sprintf("func %s(err error) {\n\tif err != nil {\n\t\tlog.Printf(\"error: %%v\", err) // TODO: 按站点自定义\n\t}\n}\n", s.Name)
}

func appendText(src []byte, text string) []byte {
	var b bytes.Buffer
	b.Write(src)
	if len(src) > 0 && src[len(src)-1] != '\n' {
		b.WriteByte('\n')
	}
	b.WriteByte('\n')
	b.WriteString(text)
	return b.Bytes()
}

func writeFileAtomic(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

type handlerInfo struct {
	Defined    map[string]bool
	MaxNum     int
	HasHandle  bool
	HasLog     bool
	UsesHandle bool // 已有函数体里是否还在调用 Handle（06 及更早的产物）
}

// inspectHandler 读取已有 handler 文件里的函数名、最大编号、以及 Handle / log 的使用情况。
func inspectHandler(src []byte) (handlerInfo, error) {
	info := handlerInfo{Defined: map[string]bool{}}
	if len(bytes.TrimSpace(src)) == 0 {
		return info, nil
	}
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "handler.go", src, parser.ParseComments)
	if err != nil {
		return info, fmt.Errorf("解析已有 %s 失败: %w", handlerFile, err)
	}
	if f.Name.Name != pkgName {
		return info, fmt.Errorf("已有 %s 的包名是 %q，期望 %q", handlerFile, f.Name.Name, pkgName)
	}
	for _, d := range f.Decls {
		fd, ok := d.(*ast.FuncDecl)
		if !ok || fd.Recv != nil {
			continue
		}
		info.Defined[fd.Name.Name] = true
		if fd.Name.Name == "Handle" {
			info.HasHandle = true
		}
		if n := mustNum(fd.Name.Name); n > info.MaxNum {
			info.MaxNum = n
		}
		if fd.Name.Name != "Handle" && fd.Body != nil {
			ast.Inspect(fd.Body, func(n ast.Node) bool {
				if id, ok := n.(*ast.Ident); ok && id.Name == "Handle" {
					info.UsesHandle = true
				}
				return !info.UsesHandle
			})
		}
	}
	for _, imp := range f.Imports {
		if strings.Trim(imp.Path.Value, `"`) == "log" {
			info.HasLog = true
		}
	}
	return info, nil
}

// ensureLogImportText 在缺少 "log" 时于 package 语句后插入一个 import 声明。
func ensureLogImportText(src []byte) ([]byte, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "handler.go", src, parser.ImportsOnly)
	if err != nil {
		return nil, err
	}
	for _, imp := range f.Imports {
		if strings.Trim(imp.Path.Value, `"`) == "log" {
			return src, nil
		}
	}
	tf := fset.File(f.Pos())
	pos := tf.Offset(f.Name.End())
	idx := bytes.IndexByte(src[pos:], '\n')
	if idx < 0 {
		return append(src, []byte("\n\nimport \"log\"\n")...), nil
	}
	insertAt := pos + idx + 1
	var out bytes.Buffer
	out.Write(src[:insertAt])
	out.WriteString("\nimport \"log\"\n")
	out.Write(src[insertAt:])
	return out.Bytes(), nil
}
