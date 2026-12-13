package handler

import (
	"strconv"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/Wei-Shaw/sub2api/internal/service/invoice"
	"github.com/gin-gonic/gin"
)

// RedeemHandler handles redeem code-related requests
type RedeemHandler struct {
	redeemService  *service.RedeemService
	invoiceService *invoice.InvoiceService
}

// NewRedeemHandler creates a new RedeemHandler
func NewRedeemHandler(redeemService *service.RedeemService) *RedeemHandler {
	return &RedeemHandler{
		redeemService: redeemService,
	}
}

// SetInvoiceService attaches the optional InvoiceService used to enrich main-site redeem history.
func (h *RedeemHandler) SetInvoiceService(invoiceService *invoice.InvoiceService) {
	if h != nil {
		h.invoiceService = invoiceService
	}
}

var allowedRedeemHistoryTypes = map[string]struct{}{
	service.RedeemTypeBalance:              {},
	service.RedeemTypePaymentBalance:       {},
	service.AdjustmentTypeAdminBalance:     {},
	service.RedeemTypeConcurrency:          {},
	service.AdjustmentTypeAdminConcurrency: {},
	service.RedeemTypeSubscription:         {},
	service.RedeemTypeInvitation:           {},
	service.RedeemTypeSubsiteBonus:         {},
	service.RedeemTypeAffiliateBalance:     {},
	service.RedeemTypeCryptoRevoke:         {},
	service.RedeemTypeInvoiceFee:           {},
	service.RedeemTypeInvoiceFeeRefund:     {},
}

func isSubsiteRedeemScope(c *gin.Context) bool {
	if c == nil || c.Request == nil {
		return false
	}
	if tenant, ok := service.SubsiteTenantFromContext(c.Request.Context()); ok && tenant != nil && tenant.IsActive() {
		return true
	}
	if subject, ok := middleware2.GetAuthSubjectFromContext(c); ok && subject.SubsiteID != nil && *subject.SubsiteID > 0 {
		return true
	}
	return false
}

func parseRedeemHistoryTypeQuery(c *gin.Context) (string, bool) {
	raw, exists := c.GetQuery("type")
	if !exists {
		return "", true
	}
	codeType := strings.TrimSpace(raw)
	if codeType == "" {
		return "", true
	}
	if codeType == "bonus" {
		return service.RedeemTypeSubsiteBonus, true
	}
	if codeType == service.RedeemTypeSubsiteBonus {
		if isSubsiteRedeemScope(c) {
			return "", false
		}
	}
	if _, ok := allowedRedeemHistoryTypes[codeType]; !ok {
		return "", false
	}
	return codeType, true
}

func (h *RedeemHandler) buildSanitizedRedeemHistoryDTOs(c *gin.Context, userID int64, codes []service.RedeemCode) []dto.RedeemCode {
	var enrichMap map[int64]invoice.RedeemInvoiceEnrichment
	ctx := c.Request.Context()
	if h != nil && h.invoiceService != nil && len(codes) > 0 {
		if h.invoiceService.IsEnabled(ctx) {
			snaps := make([]invoice.RedeemCodeSnapshot, len(codes))
			for i := range codes {
				snaps[i] = invoice.RedeemCodeSnapshot{
					ID:         codes[i].ID,
					SubsiteID:  codes[i].SubsiteID,
					Status:     codes[i].Status,
					Type:       codes[i].Type,
					Code:       codes[i].Code,
					CodePrefix: codes[i].CodePrefix,
					SourceRef:  codes[i].SourceRef,
					Value:      codes[i].Value,
				}
			}
			if m, err := h.invoiceService.EnrichRedeemHistoryForUser(ctx, userID, snaps); err == nil && len(m) > 0 {
				enrichMap = m
			}
		}
	}

	out := make([]dto.RedeemCode, 0, len(codes))
	for i := range codes {
		item := sanitizeUserRedeemCodeDTO(dto.RedeemCodeFromService(&codes[i]))
		if item == nil {
			continue
		}
		if enrichMap != nil {
			if enrichment, exists := enrichMap[codes[i].ID]; exists {
				dto.ApplyRedeemInvoiceEnrichment(item, enrichment)
			}
		}
		out = append(out, *item)
	}
	return out
}

// RedeemRequest represents the redeem code request payload
type RedeemRequest struct {
	Code string `json:"code" binding:"required"`
}

func sanitizeUserRedeemCodeDTO(item *dto.RedeemCode) *dto.RedeemCode {
	if item == nil {
		return nil
	}
	item.SubsiteID = nil
	if item.Type == service.RedeemTypeSubsiteBonus {
		item.Type = "bonus"
	}
	if item.NewSubsiteBonusBalance != nil {
		item.NewBonusBalance = item.NewSubsiteBonusBalance
		item.NewSubsiteBonusBalance = nil
	}
	return item
}

// Redeem handles redeeming a code
// POST /api/v1/redeem
func (h *RedeemHandler) Redeem(c *gin.Context) {
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}

	var req RedeemRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}

	result, err := h.redeemService.Redeem(c.Request.Context(), subject.UserID, req.Code)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	response.Success(c, sanitizeUserRedeemCodeDTO(dto.RedeemCodeFromService(result)))
}

// GetHistory returns the user's redemption history
// GET /api/v1/redeem/history
func (h *RedeemHandler) GetHistory(c *gin.Context) {
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}

	codeType, validType := parseRedeemHistoryTypeQuery(c)
	if !validType {
		response.BadRequest(c, "Invalid type")
		return
	}

	// Keep the legacy array response for clients that do not request pagination.
	if c.Request.URL.Query().Has("page") || c.Request.URL.Query().Has("page_size") {
		page, pageSize := 1, 20
		for name, target := range map[string]*int{"page": &page, "page_size": &pageSize} {
			if raw, exists := c.GetQuery(name); exists {
				value, err := strconv.Atoi(raw)
				if err != nil || value < 1 {
					response.BadRequest(c, "Invalid "+name)
					return
				}
				*target = value
			}
		}
		if pageSize > 100 {
			pageSize = 100
		}
		pageSize = response.ClampPageSize(c, pageSize)
		if page-1 > int(^uint(0)>>1)/pageSize {
			response.BadRequest(c, "Invalid page")
			return
		}
		codes, result, err := h.redeemService.GetUserHistoryPaginatedWithType(
			c.Request.Context(),
			subject.UserID,
			pagination.PaginationParams{Page: page, PageSize: pageSize},
			codeType,
		)
		if err != nil {
			response.ErrorFrom(c, err)
			return
		}
		out := h.buildSanitizedRedeemHistoryDTOs(c, subject.UserID, codes)
		response.Paginated(c, out, result.Total, page, pageSize)
		return
	}

	// Default limit is 25
	limit := 25
	var (
		codes []service.RedeemCode
		err   error
	)
	if codeType != "" {
		codes, _, err = h.redeemService.GetUserHistoryPaginatedWithType(
			c.Request.Context(),
			subject.UserID,
			pagination.PaginationParams{Page: 1, PageSize: limit},
			codeType,
		)
	} else {
		codes, err = h.redeemService.GetUserHistory(c.Request.Context(), subject.UserID, limit)
	}
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	out := h.buildSanitizedRedeemHistoryDTOs(c, subject.UserID, codes)
	response.Success(c, out)
}
