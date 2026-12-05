package main

import (
	"fmt"
	"go/ast"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
)

// versionedImportPath 返回主文件里指向旧版本目录的包路径（磁盘路径），没有则返回 ""。
func versionedImportPath(f *ast.File, prefix, baseDir string) string {
	versionPrefix := prefix + "/" + outDir + "/"
	for _, imp := range f.Imports {
		p := strings.Trim(imp.Path.Value, `"`)
		if !strings.HasPrefix(p, versionPrefix) {
			continue
		}
		seg := p[strings.LastIndex(p, "/")+1:]
		return filepath.Join(baseDir, outDir, seg)
	}
	return ""
}

// ensureCanonicalImport 把 import 统一成 <module>/errsep，返回是否改动。
func ensureCanonicalImport(f *ast.File, canonical, prefix, alias string) (bool, error) {
	versionPrefix := prefix + "/" + outDir + "/"
	sawVersioned := false

	for _, imp := range f.Imports {
		p := strings.Trim(imp.Path.Value, `"`)
		switch {
		case p == canonical:
			if imp.Name == nil {
				imp.Name = ast.NewIdent(alias)
				fmt.Fprintf(errW, "提示: 已为 %s 补上别名 %q，若旧代码用 %s. 引用请一并改名\n", p, alias, pkgName)
				return true, nil
			}
			return false, nil
		case strings.HasPrefix(p, versionPrefix):
			imp.Path.Value = strconv.Quote(canonical)
			if imp.Name == nil {
				imp.Name = ast.NewIdent(alias)
			}
			sawVersioned = true
		}
	}
	if sawVersioned {
		return true, nil
	}

	for _, imp := range f.Imports {
		if imp.Name != nil && imp.Name.Name == alias {
			return false, fmt.Errorf("已存在别名为 %q 的 import %s，请先改掉别名", alias, imp.Path.Value)
		}
	}

	spec := &ast.ImportSpec{
		Name: ast.NewIdent(alias),
		Path: &ast.BasicLit{Kind: token.STRING, Value: strconv.Quote(canonical)},
	}
	f.Imports = append(f.Imports, spec)
	declared := false
	for _, d := range f.Decls {
		if gd, ok := d.(*ast.GenDecl); ok && gd.Tok == token.IMPORT {
			gd.Specs = append(gd.Specs, spec)
			gd.Lparen = token.Pos(1)
			declared = true
			break
		}
	}
	if !declared {
		f.Decls = append([]ast.Decl{&ast.GenDecl{Tok: token.IMPORT, Specs: []ast.Spec{spec}}}, f.Decls...)
	}
	return true, nil
}
