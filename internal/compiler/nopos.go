package compiler

import (
	"go/ast"
	"go/token"
)

// noPos clears the positions go/parser gave a node: placed into a synthetic file, they would read as its first line.
func noPos(n ast.Node) {
	ast.Inspect(n, func(n ast.Node) bool {
		noPosExpr(n)
		noPosStmt(n)
		return true
	})
}

// spread keeps a call's ... valid without a real position.
func spread(p token.Pos) token.Pos {
	if p.IsValid() {
		return 1
	}
	return token.NoPos
}

func noPosExpr(n ast.Node) {
	switch x := n.(type) {
	case *ast.Ident:
		x.NamePos = token.NoPos
	case *ast.BasicLit:
		x.ValuePos, x.ValueEnd = token.NoPos, token.NoPos
	case *ast.CallExpr:
		x.Lparen, x.Rparen, x.Ellipsis = token.NoPos, token.NoPos, spread(x.Ellipsis)
	case *ast.IndexExpr:
		x.Lbrack, x.Rbrack = token.NoPos, token.NoPos
	case *ast.IndexListExpr:
		x.Lbrack, x.Rbrack = token.NoPos, token.NoPos
	case *ast.SliceExpr:
		x.Lbrack, x.Rbrack = token.NoPos, token.NoPos
	case *ast.TypeAssertExpr:
		x.Lparen, x.Rparen = token.NoPos, token.NoPos
	case *ast.StarExpr:
		x.Star = token.NoPos
	case *ast.UnaryExpr:
		x.OpPos = token.NoPos
	case *ast.BinaryExpr:
		x.OpPos = token.NoPos
	case *ast.ParenExpr:
		x.Lparen, x.Rparen = token.NoPos, token.NoPos
	case *ast.KeyValueExpr:
		x.Colon = token.NoPos
	case *ast.CompositeLit:
		x.Lbrace, x.Rbrace = token.NoPos, token.NoPos
	case *ast.FuncType:
		x.Func = token.NoPos
	case *ast.FieldList:
		x.Opening, x.Closing = token.NoPos, token.NoPos
	case *ast.ArrayType:
		x.Lbrack = token.NoPos
	case *ast.MapType:
		x.Map = token.NoPos
	case *ast.ChanType:
		x.Begin, x.Arrow = token.NoPos, token.NoPos
	case *ast.InterfaceType:
		x.Interface = token.NoPos
	case *ast.StructType:
		x.Struct = token.NoPos
	case *ast.Ellipsis:
		x.Ellipsis = token.NoPos
	case *ast.BlockStmt:
		x.Lbrace, x.Rbrace = token.NoPos, token.NoPos
	}
}

func noPosStmt(n ast.Node) {
	switch s := n.(type) {
	case *ast.AssignStmt:
		s.TokPos = token.NoPos
	case *ast.ReturnStmt:
		s.Return = token.NoPos
	case *ast.IfStmt:
		s.If = token.NoPos
	case *ast.ForStmt:
		s.For = token.NoPos
	case *ast.RangeStmt:
		s.For, s.TokPos, s.Range = token.NoPos, token.NoPos, token.NoPos
	case *ast.SwitchStmt:
		s.Switch = token.NoPos
	case *ast.TypeSwitchStmt:
		s.Switch = token.NoPos
	case *ast.CaseClause:
		s.Case, s.Colon = token.NoPos, token.NoPos
	case *ast.DeferStmt:
		s.Defer = token.NoPos
	case *ast.GoStmt:
		s.Go = token.NoPos
	case *ast.BranchStmt:
		s.TokPos = token.NoPos
	case *ast.IncDecStmt:
		s.TokPos = token.NoPos
	case *ast.GenDecl:
		s.TokPos, s.Lparen, s.Rparen = token.NoPos, token.NoPos, token.NoPos
	case *ast.LabeledStmt:
		s.Colon = token.NoPos
	case *ast.EmptyStmt:
		s.Semicolon = token.NoPos
	case *ast.SendStmt:
		s.Arrow = token.NoPos
	}
}
