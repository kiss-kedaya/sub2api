package handler

import (
	"github.com/Wei-Shaw/sub2api/internal/handler/admin"
	"github.com/Wei-Shaw/sub2api/internal/service"
	subemail "github.com/Wei-Shaw/sub2api/internal/service/email"
)

func ProvideAccountOpsHandler(svc *service.AccountOpsService, email *subemail.EmailService, totp *service.TotpService, users *service.UserService) *admin.AccountOpsHandler {
	h := admin.NewAccountOpsHandler(svc, email)
	h.SetStepUpDependencies(totp, users)
	return h
}
