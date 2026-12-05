package routes

import (
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"

	"github.com/gin-gonic/gin"
)

// withKeyRotationGate 在单条写入或充值发起路由前挂载密钥轮换门禁。
//
// 只读历史查询路由（如订单列表、流水、历史发票）刻意不挂载门禁，避免未轮换
// Key 的用户在账单页看到全空白。路由单测在门禁为 nil 时保持原行为不 panic。
func withKeyRotationGate(gate middleware.KeyRotationGateMiddleware, handlers ...gin.HandlerFunc) []gin.HandlerFunc {
	if gate == nil {
		return handlers
	}
	chain := make([]gin.HandlerFunc, 0, len(handlers)+1)
	chain = append(chain, gin.HandlerFunc(gate))
	chain = append(chain, handlers...)
	return chain
}
