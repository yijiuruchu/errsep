package main

import (
	"fmt"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

func isMainPackage(file string) bool {
	f, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.PackageClauseOnly)
	return err == nil && f.Name != nil && f.Name.Name == "main"
}

// isGoFile 判断是否 .go 文件（排除 _test.go，测试文件不参与生成）。
func isGoFile(path string) bool {
	return strings.HasSuffix(path, ".go") && !strings.HasSuffix(path, "_test.go")
}

// collectTargets 把位置参数展开成 .go 文件列表：
//   - 文件：直接加入（跳过非 .go）
//   - 目录：递归扫描其中所有 .go 文件（跳过 _test.go）
//
// 返回按路径排序去重后的列表。
func collectTargets(args []string) ([]string, error) {
	seen := map[string]bool{}
	var files []string
	add := func(p string) {
		abs, err := filepath.Abs(p)
		if err != nil {
			return
		}
		key := strings.ToLower(filepath.Clean(abs))
		if !seen[key] {
			seen[key] = true
			files = append(files, abs)
		}
	}

	for _, arg := range args {
		fi, err := os.Stat(arg)
		if err != nil {
			return nil, fmt.Errorf("找不到目标 %s: %w", arg, err)
		}
		if fi.IsDir() {
			err := filepath.WalkDir(arg, func(path string, d os.DirEntry, walkErr error) error {
				if walkErr != nil {
					return walkErr
				}
				if d.IsDir() {
					// 跳过工具生成的 errsep 输出目录，避免把自己扫进来。
					if d.Name() == outDir {
						return filepath.SkipDir
					}
					return nil
				}
				if isGoFile(path) {
					add(path)
				}
				return nil
			})
			if err != nil {
				return nil, fmt.Errorf("扫描目录 %s 失败: %w", arg, err)
			}
		} else {
			if isGoFile(arg) {
				add(arg)
			} else {
				fmt.Fprintf(errW, "警告: 跳过非 .go 文件 %s\n", arg)
			}
		}
	}
	sort.Strings(files)
	return files, nil
}

// findModulePrefix 从 main.go 所在目录向上找 go.mod，确定包的 import 前缀。
func findModulePrefix(mainFile string) (string, error) {
	baseDir := filepath.Dir(mainFile)
	dir := baseDir
	for {
		data, err := os.ReadFile(filepath.Join(dir, "go.mod"))
		if err == nil {
			for _, line := range strings.Split(string(data), "\n") {
				fields := strings.Fields(strings.TrimSpace(line))
				if len(fields) >= 2 && fields[0] == "module" {
					rel, err := filepath.Rel(dir, baseDir)
					if err != nil {
						return "", err
					}
					if rel == "." {
						return fields[1], nil
					}
					return fields[1] + "/" + filepath.ToSlash(rel), nil
				}
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return "", fmt.Errorf("无法确定 import 前缀（向上未找到 go.mod）")
}
