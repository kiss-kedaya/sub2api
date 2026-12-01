package repository

import (
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

func TestBuildOpsErrorLogsWhere_QueryUsesQualifiedColumns(t *testing.T) {
	filter := &service.OpsErrorLogFilter{
		Query: "ACCESS_DENIED",
	}

	where, args := buildOpsErrorLogsWhere(filter)
	if where == "" {
		t.Fatalf("where should not be empty")
	}
	if len(args) != 1 {
		t.Fatalf("args len = %d, want 1", len(args))
	}
	if !strings.Contains(where, "e.request_id ILIKE $") {
		t.Fatalf("where should include qualified request_id condition: %s", where)
	}
	if !strings.Contains(where, "e.client_request_id ILIKE $") {
		t.Fatalf("where should include qualified client_request_id condition: %s", where)
	}
	if !strings.Contains(where, "e.error_message ILIKE $") {
		t.Fatalf("where should include qualified error_message condition: %s", where)
	}
}

func TestBuildOpsErrorLogsWhere_UserQueryUsesExistsSubquery(t *testing.T) {
	filter := &service.OpsErrorLogFilter{
		UserQuery: "admin@",
	}

	where, args := buildOpsErrorLogsWhere(filter)
	if where == "" {
		t.Fatalf("where should not be empty")
	}
	if len(args) != 1 {
		t.Fatalf("args len = %d, want 1", len(args))
	}
	if !strings.Contains(where, "EXISTS (SELECT 1 FROM users u WHERE u.id = e.user_id AND u.email ILIKE $") {
		t.Fatalf("where should include EXISTS user email condition: %s", where)
	}
}

func TestBuildOpsErrorLogsWhere_EscapesLikeWildcardsInQueryAndUserQuery(t *testing.T) {
	filter := &service.OpsErrorLogFilter{
		RequestID: "req_100%",
		Query:     `err_50%\detail`,
		UserQuery: `alice_50%\@example.com`,
	}

	where, args := buildOpsErrorLogsWhere(filter)
	if !strings.Contains(where, "(e.request_id = $1 OR e.client_request_id = $1)") {
		t.Fatalf("exact request_id optimization must remain intact, got: %s", where)
	}
	if !strings.Contains(where, "(e.request_id ILIKE $2 OR e.client_request_id ILIKE $2 OR e.error_message ILIKE $2)") {
		t.Fatalf("query filter should use ILIKE on $2, got: %s", where)
	}
	if !strings.Contains(where, "EXISTS (SELECT 1 FROM users u WHERE u.id = e.user_id AND u.email ILIKE $3)") {
		t.Fatalf("user_query filter should use ILIKE on $3, got: %s", where)
	}
	if len(args) != 3 {
		t.Fatalf("args len = %d, want 3 (%v)", len(args), args)
	}
	if args[0] != "req_100%" {
		t.Fatalf("exact request_id arg must remain unescaped, got %q", args[0])
	}
	if args[1] != `%err\_50\%\\detail%` {
		t.Fatalf("query arg wildcard escaping mismatch: got %q", args[1])
	}
	if args[2] != `%alice\_50\%\\@example.com%` {
		t.Fatalf("user_query arg wildcard escaping mismatch: got %q", args[2])
	}
}
