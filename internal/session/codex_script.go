package session

import (
	"strings"

	"github.com/tdewolff/parse/v2"
	"github.com/tdewolff/parse/v2/js"
)

// The script has no ID in common with its CommandExecution records. Keep
// literal requests on the script. Never evaluate transcript code.
func scriptSandbox(input, policy string) *Sandbox {
	if !strings.Contains(input, "exec_command") {
		return nil
	}
	tree, err := js.Parse(parse.NewInputString(input), js.Options{})
	if err != nil {
		return nil
	}
	var calls scriptCommands
	js.Walk(&calls, tree)
	if !calls.found {
		return nil
	}
	s := &Sandbox{Policy: policy, Execution: SandboxUnknown}
	if calls.escalated || !calls.unknown {
		s.EscalationRequested = &calls.escalated
	}
	return s
}

type scriptCommands struct {
	found, escalated, unknown bool
}

func (v *scriptCommands) Exit(js.INode) {}

func (v *scriptCommands) Enter(node js.INode) js.IVisitor {
	switch n := node.(type) {
	case *js.FuncDecl, *js.ArrowFunc, *js.MethodDecl:
		return nil
	case *js.IfStmt:
		js.Walk(v, n.Cond)
		return nil
	case *js.CondExpr:
		js.Walk(v, n.Cond)
		return nil
	case *js.SwitchStmt:
		js.Walk(v, n.Init)
		return nil
	case *js.TryStmt:
		js.Walk(v, n.Body)
		if n.Finally != nil {
			js.Walk(v, n.Finally)
		}
		return nil
	case *js.WhileStmt:
		js.Walk(v, n.Cond)
		return nil
	case *js.ForStmt:
		js.Walk(v, n.Init)
		js.Walk(v, n.Cond)
		return nil
	case *js.ForInStmt:
		js.Walk(v, n.Value)
		return nil
	case *js.ForOfStmt:
		js.Walk(v, n.Value)
		return nil
	case *js.BinaryExpr:
		switch n.Op {
		case js.AndToken, js.OrToken, js.NullishToken, js.AndEqToken, js.OrEqToken, js.NullishEqToken:
			js.Walk(v, n.X)
			return nil
		}
	case *js.CallExpr:
		v.visitCall(n)
	}
	return v
}

func (v *scriptCommands) visitCall(call *js.CallExpr) {
	method, ok := call.X.(*js.DotExpr)
	if !ok || method.Y.String() != "exec_command" {
		return
	}
	receiver, ok := method.X.(*js.Var)
	if !ok || receiver.Decl != js.NoDecl || string(receiver.Data) != "tools" {
		return
	}
	v.found = true
	request := scriptRequest(call.Args)
	if request == nil {
		v.unknown = true
	} else if *request {
		v.escalated = true
	}
}

func scriptRequest(args js.Args) *bool {
	if len(args.List) != 1 {
		return nil
	}
	obj, ok := args.List[0].Value.(*js.ObjectExpr)
	if !ok {
		return nil
	}
	request := new(false)
	for _, field := range obj.List {
		if field.Name == nil || field.Name.IsComputed() {
			request = nil
			continue
		}
		switch string(field.Name.Literal.Data) {
		case "sandbox_permissions", "'sandbox_permissions'", `"sandbox_permissions"`:
			switch scriptLiteral(field.Value) {
			case "require_escalated":
				request = new(true)
			case "use_default":
				request = new(false)
			default:
				request = nil
			}
		}
	}
	return request
}

func scriptLiteral(expr js.IExpr) string {
	switch value := expr.(type) {
	case *js.LiteralExpr:
		if value.TokenType == js.StringToken {
			return string(value.Data[1 : len(value.Data)-1])
		}
	case *js.TemplateExpr:
		if value.Tag == nil && len(value.List) == 0 {
			return string(value.Tail[1 : len(value.Tail)-1])
		}
	}
	return ""
}
