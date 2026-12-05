package agent

import (
	"go/ast"
	"go/parser"
	"go/token"
	"slices"
	"strconv"
	"testing"
)

func handleCommandSwitchCases(t *testing.T) []string {
	t.Helper()

	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "command_handler.go", nil, 0)
	if err != nil {
		t.Fatalf("parse command_handler.go: %v", err)
	}

	var cases []string
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "handleCommand" || fn.Recv == nil {
			continue
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			if len(cases) > 0 {
				return false
			}
			stmt, ok := n.(*ast.SwitchStmt)
			if !ok {
				return true
			}
			for _, clause := range stmt.Body.List {
				cc, ok := clause.(*ast.CaseClause)
				if !ok {
					continue
				}
				for _, expr := range cc.List {
					lit, ok := expr.(*ast.BasicLit)
					if !ok || lit.Kind != token.STRING {
						continue
					}
					value, err := strconv.Unquote(lit.Value)
					if err != nil {
						t.Fatalf("unquote %s: %v", lit.Value, err)
					}
					cases = append(cases, value)
				}
			}
			return false
		})
		if len(cases) > 0 {
			break
		}
	}
	return cases
}

func TestHandledCommandsMatchTheHandlerSwitch(t *testing.T) {
	fromSwitch := handleCommandSwitchCases(t)
	if len(fromSwitch) == 0 {
		t.Fatal("no command cases found in handleCommand")
	}
	slices.Sort(fromSwitch)

	declared := HandledCommands()
	slices.Sort(declared)

	if !slices.Equal(fromSwitch, declared) {
		t.Fatalf("handledCommands and the handleCommand switch disagree:\n  switch:   %v\n  declared: %v",
			fromSwitch, declared)
	}
}

func TestHandledCommandsReturnsACopy(t *testing.T) {
	first := HandledCommands()
	if len(first) == 0 {
		t.Fatal("no handled commands")
	}
	first[0] = "/mutated"
	if slices.Contains(HandledCommands(), "/mutated") {
		t.Fatal("HandledCommands exposes the internal slice")
	}
}
