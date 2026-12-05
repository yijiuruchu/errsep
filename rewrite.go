package main

import (
	"fmt"
	"go/ast"
	"go/token"
	"strconv"
)

func mustNum(name string) int {
	m := handlerNameRe.FindStringSubmatch(name)
	if m == nil {
		return 0
	}
	n, _ := strconv.Atoi(m[1])
	return n
}

func matchConverted(call *ast.CallExpr) (string, bool) {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return "", false
	}
	pkg, ok := sel.X.(*ast.Ident)
	if !ok || pkg.Name != impAlias || len(call.Args) != 1 {
		return "", false
	}
	if !handlerNameRe.MatchString(sel.Sel.Name) {
		return "", false
	}
	return sel.Sel.Name, true
}

type rewriter struct {
	fset    *token.FileSet
	sites   []site
	planned map[*ast.AssignStmt]site
	rules   map[string]string // 占位符变量名 -> 默认策略
	used    map[string]bool
	nextNum int
	width   int
}

func newRewriter(fset *token.FileSet, defined map[string]bool, maxDef, maxRef, width int, rules map[string]string) *rewriter {
	used := map[string]bool{}
	for name := range defined {
		used[name] = true
	}
	start := maxDef
	if maxRef > start {
		start = maxRef
	}
	return &rewriter{
		fset:    fset,
		planned: map[*ast.AssignStmt]site{},
		rules:   rules,
		used:    used,
		nextNum: start + 1,
		width:   width,
	}
}

// triggerIndex 找到赋值左侧的占位符变量，并返回它的默认策略。
func (r *rewriter) triggerIndex(a *ast.AssignStmt) (int, string, bool) {
	for i, lhs := range a.Lhs {
		if id, ok := lhs.(*ast.Ident); ok {
			if policy, ok := r.rules[id.Name]; ok {
				return i, policy, true
			}
		}
	}
	return -1, "", false
}

func (r *rewriter) name(n int) string {
	return fmt.Sprintf("%s%0*d", srcPrefix, r.width, n)
}

func (r *rewriter) warnf(pos token.Pos, format string, args ...any) {
	fmt.Fprintf(errW, "警告 %s: %s\n", r.fset.Position(pos), fmt.Sprintf(format, args...))
}

func (r *rewriter) alloc() string {
	for r.used[r.name(r.nextNum)] {
		r.nextNum++
	}
	name := r.name(r.nextNum)
	r.used[name] = true
	r.nextNum++
	return name
}

// call 构造 de.ErrSepNN(arg) 调用，并继承原语句的位置。
//
// 位置不能省：新节点的 Ident / CallExpr 如果都是 NoPos，go/printer 输出时不知道
// 该节点"在哪"，会一直把上一条语句的行尾注释攒着，直到打印到一个有真实位置的
// 节点（通常是参数表达式）才倒出来，于是注释被塞进 `de.` 和 `ErrSepNN` 之间，
// 变成 `de. // 注释` 换行再 `ErrSepNN(...)`。
// 把 pos 复制到 `de`、`ErrSepNN` 和左括号之后，printer 打印前就知道位置已经
// 越过注释，会先把注释输出完，代码格式保持不变。
func (r *rewriter) call(name string, arg ast.Expr, pos token.Pos) *ast.CallExpr {
	x := ast.NewIdent(impAlias)
	x.NamePos = pos
	sel := ast.NewIdent(name)
	sel.NamePos = pos
	return &ast.CallExpr{
		Fun:    &ast.SelectorExpr{X: x, Sel: sel},
		Args:   []ast.Expr{arg},
		Lparen: pos,
	}
}

func (r *rewriter) visit(n ast.Node) bool {
	switch node := n.(type) {
	case *ast.BlockStmt:
		node.List = r.rewriteList(node.List)
	case *ast.CaseClause:
		node.Body = r.rewriteList(node.Body)
	case *ast.CommClause:
		node.Body = r.rewriteList(node.Body)
	case *ast.IfStmt:
		r.rewriteInit(&node.Init)
	case *ast.ForStmt:
		r.rewriteInit(&node.Init)
	case *ast.SwitchStmt:
		r.rewriteInit(&node.Init)
	case *ast.TypeSwitchStmt:
		r.rewriteInit(&node.Init)
	}
	return true
}

// plan 先按源码顺序给每个占位符分配编号，再进行改写。
// 如果边遍历边分配，块内语句会先于 if/for/switch 的 init 被处理，编号顺序就会跳。
func (r *rewriter) plan(f *ast.File) {
	// 记录 init 语句及其守卫表达式：条件里若再读 ErrSep，改写会改变语义
	guards := map[ast.Stmt]ast.Node{}
	ast.Inspect(f, func(n ast.Node) bool {
		switch s := n.(type) {
		case *ast.IfStmt:
			if s.Init != nil {
				guards[s.Init] = s.Cond
			}
		case *ast.ForStmt:
			if s.Init != nil {
				guards[s.Init] = s.Cond
			}
		case *ast.SwitchStmt:
			if s.Init != nil {
				guards[s.Init] = s.Tag
			}
		case *ast.TypeSwitchStmt:
			if s.Init != nil {
				guards[s.Init] = s.Assign
			}
		}
		return true
	})

	ast.Inspect(f, func(n ast.Node) bool {
		a, ok := n.(*ast.AssignStmt)
		if !ok {
			return true
		}
		idx, policy, ok := r.triggerIndex(a)
		if !ok {
			return true
		}
		_ = idx
		trigger := a.Lhs[idx].(*ast.Ident).Name
		if g, isInit := guards[a]; isInit {
			if g != nil && usesIdent(g, trigger) {
				r.warnf(a.Pos(), "init 里给 %s 赋值且条件中又读取它，为免改变语义已跳过", trigger)
				return true
			}
			if len(a.Rhs) != 1 {
				r.warnf(a.Pos(), "init 里 %s 所在赋值有多个右值，无法安全拆分，已跳过", trigger)
				return true
			}
		}
		switch {
		case len(a.Rhs) == 1:
			// 多左侧（db, ErrSep = f()）用泛型函数接住 db，单左侧用普通函数。
			r.planned[a] = site{Name: r.alloc(), IsMulti: len(a.Lhs) > 1, Policy: policy}
		case len(a.Rhs) == len(a.Lhs):
			r.planned[a] = site{Name: r.alloc(), IsMulti: false, Policy: policy}
		default:
			r.warnf(a.Pos(), "%s 所在赋值右侧有 %d 个表达式、左侧 %d 个，无法安全拆分，已跳过",
				trigger, len(a.Rhs), len(a.Lhs))
		}
		return true
	})
}

// rewriteInit 处理 if/for/switch 的 init 语句。
// 可能拆成两条语句的情况已经在 plan 阶段排除，这里只会得到一条。
func (r *rewriter) rewriteInit(init *ast.Stmt) {
	if init == nil || *init == nil {
		return
	}
	repl := r.rewriteStmt(*init)
	if len(repl) == 1 {
		*init = repl[0]
	}
}

func (r *rewriter) rewriteList(list []ast.Stmt) []ast.Stmt {
	out := make([]ast.Stmt, 0, len(list)+2)
	for _, stmt := range list {
		out = append(out, r.rewriteStmt(stmt)...)
	}
	return out
}

func (r *rewriter) rewriteStmt(stmt ast.Stmt) []ast.Stmt {
	switch s := stmt.(type) {
	case *ast.LabeledStmt:
		repl := r.rewriteStmt(s.Stmt)
		if len(repl) == 1 {
			s.Stmt = repl[0]
		}
		return []ast.Stmt{s}
	case *ast.AssignStmt:
		return r.rewriteAssign(s)
	}
	return []ast.Stmt{stmt}
}

func (r *rewriter) rewriteAssign(a *ast.AssignStmt) []ast.Stmt {
	idx, _, ok := r.triggerIndex(a)
	if !ok {
		return []ast.Stmt{a} // 已转换过的调用，原样保留
	}
	plan, ok := r.planned[a]
	if !ok {
		return []ast.Stmt{a} // plan 阶段判定为跳过
	}

	if len(a.Rhs) == 1 {
		target := a.Rhs[0]
		rest := removeAt(a.Lhs, idx)
		call := r.call(plan.Name, target, a.Pos())
		r.sites = append(r.sites, plan)
		if len(rest) == 0 {
			// 只有 ErrSep = f() 这一处，直接变成 de.ErrSepNN(f())
			return []ast.Stmt{&ast.ExprStmt{X: call}}
		}
		// db, ErrSep = f()  ->  db := de.ErrSepNN(f())
		// 泛型函数接住 db 的值，错误在函数内部处理。
		return []ast.Stmt{&ast.AssignStmt{
			Lhs: rest,
			Tok: tokFor(a.Tok, rest),
			Rhs: []ast.Expr{call},
		}}
	}

	// a, ErrSep, b = 1, err, 2  ->  a, b = 1, 2 ; de.ErrSep01(err)
	target := a.Rhs[idx]
	restLhs := removeAt(a.Lhs, idx)
	restRhs := removeAt(a.Rhs, idx)
	r.sites = append(r.sites, plan)
	return []ast.Stmt{
		&ast.AssignStmt{Lhs: restLhs, Tok: tokFor(a.Tok, restLhs), Rhs: restRhs},
		&ast.ExprStmt{X: r.call(plan.Name, target, a.Pos())},
	}
}

func removeAt(list []ast.Expr, idx int) []ast.Expr {
	out := make([]ast.Expr, 0, len(list)-1)
	out = append(out, list[:idx]...)
	return append(out, list[idx+1:]...)
}

// tokFor 保留原来的 := / =，但左侧全是 _ 时不能用 :=。
func tokFor(orig token.Token, lhs []ast.Expr) token.Token {
	if orig != token.DEFINE {
		return orig
	}
	for _, e := range lhs {
		if id, ok := e.(*ast.Ident); !ok || id.Name != "_" {
			return token.DEFINE
		}
	}
	return token.ASSIGN
}

func usesIdent(n ast.Node, name string) bool {
	if n == nil {
		return false
	}
	found := false
	ast.Inspect(n, func(x ast.Node) bool {
		if id, ok := x.(*ast.Ident); ok && id.Name == name {
			found = true
		}
		return !found
	})
	return found
}

// scanRefs 统计主文件里已经存在的 de.ErrSepNN 调用。
func scanRefs(f *ast.File) (refs map[string]bool, shape map[string]bool, maxNum int) {
	refs = map[string]bool{}
	shape = map[string]bool{}
	ast.Inspect(f, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		name, ok := matchConverted(call)
		if !ok {
			return true
		}
		refs[name] = true
		if v := mustNum(name); v > maxNum {
			maxNum = v
		}
		return true
	})
	// 只在赋值右值和独立语句里能可靠判断签名形态
	ast.Inspect(f, func(n ast.Node) bool {
		switch s := n.(type) {
		case *ast.AssignStmt:
			if len(s.Rhs) == 1 {
				if call, ok := s.Rhs[0].(*ast.CallExpr); ok {
					if name, ok := matchConverted(call); ok {
						shape[name] = true
					}
				}
			}
		case *ast.ExprStmt:
			if call, ok := s.X.(*ast.CallExpr); ok {
				if name, ok := matchConverted(call); ok {
					shape[name] = false
				}
			}
		}
		return true
	})
	return refs, shape, maxNum
}
