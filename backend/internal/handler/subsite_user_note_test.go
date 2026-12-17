//go:build unit

package handler

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func runSubsiteUserNoteReq(handlerFn gin.HandlerFunc, sub *service.Subsite, method, target string, body any) *httptest.ResponseRecorder {
	raw, _ := json.Marshal(body)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	parts := strings.Split(strings.Trim(target, "/"), "/")
	c.Params = gin.Params{{Key: "id", Value: parts[len(parts)-2]}}
	c.Request = httptest.NewRequest(method, target, bytes.NewReader(raw))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(middleware2.ContextKeySubsiteOwnerSubsite, sub)
	c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: sub.OwnerUserID})
	handlerFn(c)
	return w
}

func TestSubsiteAdminHandler_UpdateUserNote(t *testing.T) {
	h, subRepo, _, _, _, _, sub := newM1TestHarness(t)

	w := runSubsiteUserNoteReq(h.UpdateUserNote, sub, http.MethodPut, "/api/v1/subsite-admin/users/101/note", map[string]any{
		"note": "  <b>VIP</b> customer  ",
	})
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"note":"VIP customer"`)
	require.Equal(t, "VIP customer", subRepo.subUsers[sub.ID][0].Note)
	require.Equal(t, sub.OwnerUserID, subRepo.noteUpdatedBy)
	require.NotEmpty(t, subRepo.auditLogs)
	require.Equal(t, "subsite.user.note.update", subRepo.auditLogs[len(subRepo.auditLogs)-1].Action)

	// Clearing the note is allowed and returns an empty note.
	w = runSubsiteUserNoteReq(h.UpdateUserNote, sub, http.MethodPut, "/api/v1/subsite-admin/users/101/note", map[string]any{
		"note": "",
	})
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"note":""`)
	require.Equal(t, "", subRepo.subUsers[sub.ID][0].Note)

	// The note field is required.
	w = runSubsiteUserNoteReq(h.UpdateUserNote, sub, http.MethodPut, "/api/v1/subsite-admin/users/101/note", map[string]any{})
	require.Equal(t, http.StatusBadRequest, w.Code)

	// Cross-subsite / main-site targets are rejected.
	w = runSubsiteUserNoteReq(h.UpdateUserNote, sub, http.MethodPut, "/api/v1/subsite-admin/users/999/note", map[string]any{
		"note": "should not stick",
	})
	require.Equal(t, http.StatusNotFound, w.Code)
}

func TestSubsiteUsage_UserNoteScopedToSubsite(t *testing.T) {
	h, subRepo, usageRepo, _, _, _, sub := newM1TestHarness(t)
	subRepo.userNotes = map[int64]string{101: "VIP customer"}
	now := time.Now().UTC()
	usageRepo.logs = []service.UsageLog{
		{
			ID: 1, UserID: 101, APIKeyID: 201, AccountID: 9001, RequestID: "req_note_owned",
			Model: "gpt-4o", ActualCost: 0.1, CreatedAt: now,
			User: &service.User{ID: 101, SubsiteID: &sub.ID},
		},
		{
			ID: 2, UserID: 999, APIKeyID: 201, AccountID: 9001, RequestID: "req_note_foreign",
			Model: "gpt-4o", ActualCost: 0.2, CreatedAt: now,
			User: &service.User{ID: 999},
		},
	}

	w := runSubsiteHandlerReq(h.ListUsage, sub, http.MethodGet, "/api/v1/subsite-admin/usage", nil)
	require.Equal(t, http.StatusOK, w.Code)

	var resp struct {
		Data struct {
			Items []map[string]any `json:"items"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.Len(t, resp.Data.Items, 2)
	require.Equal(t, "VIP customer", resp.Data.Items[0]["user_note"])
	require.Equal(t, "", resp.Data.Items[1]["user_note"])
}
