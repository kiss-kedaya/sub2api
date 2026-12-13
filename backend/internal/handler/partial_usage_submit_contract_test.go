package handler

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSemanticStreamFailoverSubmitsPartialUsageBeforeReturning(t *testing.T) {
	tests := []struct {
		name        string
		file        string
		bridgeFile  string
		bridgeFunc  string
		submitCall  string
		handleCall  string
		wiredHandle string
	}{
		{
			name:       "openai responses",
			file:       "openai_gateway_handler.go",
			submitCall: "submitResponsesUsage",
			handleCall: "handleFailoverExhausted",
		},
		{
			name:       "openai messages",
			file:       "openai_gateway_handler.go",
			submitCall: "submitMessagesUsage",
			handleCall: "handleAnthropicFailoverExhausted",
		},
		{
			name:        "gateway chat completions",
			file:        "gateway_handler_common.go",
			bridgeFile:  "gateway_handler_chat_completions.go",
			bridgeFunc:  "handleGatewayOpenAIBridge",
			submitCall:  "submitForwardUsage",
			handleCall:  "handleFailover",
			wiredHandle: "handleCCFailoverExhausted",
		},
		{
			name:        "gateway responses",
			file:        "gateway_handler_common.go",
			bridgeFile:  "gateway_handler_responses.go",
			bridgeFunc:  "handleGatewayOpenAIBridge",
			submitCall:  "submitForwardUsage",
			handleCall:  "handleFailover",
			wiredHandle: "handleResponsesFailoverExhausted",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fset := token.NewFileSet()
			file, err := parser.ParseFile(fset, filepath.Join(".", tt.file), nil, 0)
			require.NoError(t, err)

			found := false
			ast.Inspect(file, func(node ast.Node) bool {
				block, ok := node.(*ast.BlockStmt)
				if !ok {
					return true
				}
				for i := 1; i < len(block.List); i++ {
					if statementSubmitsUsage(block.List[i-1], tt.submitCall) && statementCalls(block.List[i], tt.handleCall) {
						found = true
						return false
					}
				}
				return true
			})

			require.True(t, found,
				"semantic-output failover must submit its partial usage immediately before the terminal handler")

			if tt.bridgeFile != "" {
				bridgeFset := token.NewFileSet()
				bridgeAST, err := parser.ParseFile(bridgeFset, filepath.Join(".", tt.bridgeFile), nil, 0)
				require.NoError(t, err)
				require.True(t, fileWiresBridgeFailoverHandler(bridgeAST, tt.bridgeFunc, tt.handleCall, tt.wiredHandle),
					"%s must delegate to %s with %s wired to %s", tt.bridgeFile, tt.bridgeFunc, tt.handleCall, tt.wiredHandle)
			}
		})
	}
}

func fileWiresBridgeFailoverHandler(file *ast.File, bridgeFunc, fieldName, targetHandler string) bool {
	found := false
	ast.Inspect(file, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok {
			return !found
		}
		var callee string
		switch fn := call.Fun.(type) {
		case *ast.Ident:
			callee = fn.Name
		case *ast.SelectorExpr:
			callee = fn.Sel.Name
		}
		if callee != bridgeFunc {
			return !found
		}
		for _, arg := range call.Args {
			lit, ok := arg.(*ast.CompositeLit)
			if !ok {
				continue
			}
			for _, elt := range lit.Elts {
				kv, ok := elt.(*ast.KeyValueExpr)
				if !ok {
					continue
				}
				key, ok := kv.Key.(*ast.Ident)
				if !ok || key.Name != fieldName {
					continue
				}
				switch v := kv.Value.(type) {
				case *ast.Ident:
					if v.Name == targetHandler {
						found = true
					}
				case *ast.SelectorExpr:
					if v.Sel.Name == targetHandler {
						found = true
					}
				}
			}
		}
		return !found
	})
	return found
}

// statementSubmitsUsage matches either a direct submit call or the retained-usage
// wrapper that bills the same closure once (issue #456): the partial usage of a
// semantic-output failover is still submitted immediately before the terminal
// handler, so it is never lost.
func statementSubmitsUsage(statement ast.Stmt, submitCall string) bool {
	if statementCalls(statement, submitCall) {
		return true
	}
	return statementCalls(statement, "settle") && statementCalls(statement, submitCall)
}

// statementCalls reports whether the statement mentions name, either as a call or as
// a value passed to another call (the retained-usage wrapper passes the submit
// closure as an argument).
func statementCalls(statement ast.Stmt, name string) bool {
	found := false
	ast.Inspect(statement, func(node ast.Node) bool {
		switch n := node.(type) {
		case *ast.Ident:
			if n.Name == name {
				found = true
			}
		case *ast.CallExpr:
			switch fn := n.Fun.(type) {
			case *ast.Ident:
				if fn.Name == name {
					found = true
				}
			case *ast.SelectorExpr:
				if fn.Sel.Name == name {
					found = true
				}
			}
		}
		return !found
	})
	return found
}
