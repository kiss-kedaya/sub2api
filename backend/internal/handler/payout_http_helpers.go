package handler

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// writeAlipayQRBlob streams an Alipay QR image with strict sandbox/no-store headers.
func writeAlipayQRBlob(c *gin.Context, blob *service.SubsitePayoutQRBlob, notFoundErr error) {
	if notFoundErr == nil {
		notFoundErr = service.ErrAlipayQRNotFound
	}
	if blob == nil || len(blob.Data) == 0 || !service.IsAllowedAlipayQRMIME(blob.MIME) {
		_ = response.ErrorFrom(c, notFoundErr)
		return
	}
	ext := service.AlipayQRExtForMIME(blob.MIME)
	c.Header("Cache-Control", "private, no-store")
	c.Header("Vary", "Authorization, Cookie")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Content-Security-Policy", "default-src 'none'; sandbox")
	c.Header("Content-Disposition", fmt.Sprintf(`inline; filename="alipay-qr.%s"`, ext))
	c.Data(http.StatusOK, blob.MIME, blob.Data)
}

type parsedAlipayQRUpload struct {
	Data              []byte
	AlipayAccountName *string
	VerifyMethod      string
	VerifyCode        string
}

// parseMultipartAlipayQRUpload enforces MaxBytesReader, bounded LimitReader,
// and MultipartForm.RemoveAll cleanup for Alipay QR uploads.
func parseMultipartAlipayQRUpload(c *gin.Context, tooLargeErr error) (*parsedAlipayQRUpload, bool) {
	if tooLargeErr == nil {
		tooLargeErr = service.ErrAlipayQRTooLarge
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, service.PayoutAlipayQRMaxBytes+(512<<10))
	parseErr := c.Request.ParseMultipartForm(service.PayoutAlipayQRMaxBytes + (256 << 10))
	if form := c.Request.MultipartForm; form != nil {
		defer func() { _ = form.RemoveAll() }()
	}
	if parseErr != nil {
		var maxErr *http.MaxBytesError
		if errors.As(parseErr, &maxErr) {
			_ = response.ErrorFrom(c, tooLargeErr)
			return nil, false
		}
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid multipart QR upload", "INVALID_REQUEST", nil)
		return nil, false
	}
	file, _, err := c.Request.FormFile("file")
	if err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Missing QR image file", "INVALID_REQUEST", nil)
		return nil, false
	}
	defer func() { _ = file.Close() }()

	data, err := io.ReadAll(io.LimitReader(file, service.PayoutAlipayQRMaxBytes+1))
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			_ = response.ErrorFrom(c, tooLargeErr)
			return nil, false
		}
		response.ErrorWithDetails(c, http.StatusBadRequest, "Failed to read QR image file", "INVALID_REQUEST", nil)
		return nil, false
	}
	if len(data) > service.PayoutAlipayQRMaxBytes {
		_ = response.ErrorFrom(c, tooLargeErr)
		return nil, false
	}

	var alipayAccountName *string
	if c.Request.MultipartForm != nil {
		if vals, exists := c.Request.MultipartForm.Value["alipay_account_name"]; exists && len(vals) > 0 {
			v := vals[0]
			alipayAccountName = &v
		}
	}
	return &parsedAlipayQRUpload{
		Data:              data,
		AlipayAccountName: alipayAccountName,
		VerifyMethod:      c.PostForm("verify_method"),
		VerifyCode:        c.PostForm("verify_code"),
	}, true
}

// resolveIdempotencyKey resolves Idempotency-Key from header and/or body,
// rejecting conflicting non-empty values with 400 INVALID_REQUEST.
func resolveIdempotencyKey(c *gin.Context, bodyKeyRaw string) (string, bool) {
	headerKey := strings.TrimSpace(c.GetHeader("Idempotency-Key"))
	bodyKey := strings.TrimSpace(bodyKeyRaw)
	if headerKey != "" && bodyKey != "" && headerKey != bodyKey {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Conflicting Idempotency-Key header and body field", "INVALID_REQUEST", nil)
		return "", false
	}
	if bodyKey != "" {
		return bodyKey, true
	}
	return headerKey, true
}

// userSafeWithdrawalDTO is the user/owner-safe projection of SubsiteWithdrawalRequest.
// It deliberately strips internal admin_note, owner_debt_balance, and platform operator
// identities (reviewed_by, reviewed_by_email, paid_by, paid_by_email).
// For main-site affiliate withdrawals (omitSubsiteFields=true), subsite_id and
// subsite_name are also omitted for strict white-label isolation.
type userSafeWithdrawalDTO struct {
	ID                        int64   `json:"id"`
	RequestNo                 string  `json:"request_no"`
	SourceType                string  `json:"source_type,omitempty"`
	SubsiteID                 *int64  `json:"subsite_id,omitempty"`
	SubsiteName               *string `json:"subsite_name,omitempty"`
	OwnerUserID               int64   `json:"owner_user_id"`
	OwnerEmail                string  `json:"owner_email"`
	OwnerUsername             string  `json:"owner_username"`
	Amount                    float64 `json:"amount"`
	PayoutMethod              string  `json:"payout_method"`
	SnapshotUSDTNetwork       string  `json:"snapshot_usdt_network"`
	SnapshotUSDTAddress       string  `json:"snapshot_usdt_address"`
	SnapshotUSDTLabel         string  `json:"snapshot_usdt_label"`
	SnapshotAlipayAccountName string  `json:"snapshot_alipay_account_name"`
	HasSnapshotAlipayQR       bool    `json:"has_snapshot_alipay_qr"`
	SnapshotAlipayQRMIME      string  `json:"snapshot_alipay_qr_mime"`
	SnapshotAlipayQRSHA256    string  `json:"snapshot_alipay_qr_sha256"`
	OwnerNote                 string  `json:"owner_note"`
	Status                    string  `json:"status"`
	ReviewedAt                any     `json:"reviewed_at"`
	PaidAt                    any     `json:"paid_at"`
	PayoutReference           string  `json:"payout_reference"`
	RejectReason              string  `json:"reject_reason"`
	CreatedAt                 any     `json:"created_at"`
	UpdatedAt                 any     `json:"updated_at"`
}

func toUserSafeWithdrawalDTO(w *service.SubsiteWithdrawalRequest, omitSubsiteFields bool) *userSafeWithdrawalDTO {
	if w == nil {
		return nil
	}
	dto := &userSafeWithdrawalDTO{
		ID:                        w.ID,
		RequestNo:                 w.RequestNo,
		SourceType:                w.SourceType,
		OwnerUserID:               w.OwnerUserID,
		OwnerEmail:                w.OwnerEmail,
		OwnerUsername:             w.OwnerUsername,
		Amount:                    w.Amount,
		PayoutMethod:              w.PayoutMethod,
		SnapshotUSDTNetwork:       w.SnapshotUSDTNetwork,
		SnapshotUSDTAddress:       w.SnapshotUSDTAddress,
		SnapshotUSDTLabel:         w.SnapshotUSDTLabel,
		SnapshotAlipayAccountName: w.SnapshotAlipayAccountName,
		HasSnapshotAlipayQR:       w.HasSnapshotAlipayQR,
		SnapshotAlipayQRMIME:      w.SnapshotAlipayQRMIME,
		SnapshotAlipayQRSHA256:    w.SnapshotAlipayQRSHA256,
		OwnerNote:                 w.OwnerNote,
		Status:                    w.Status,
		ReviewedAt:                w.ReviewedAt,
		PaidAt:                    w.PaidAt,
		PayoutReference:           w.PayoutReference,
		RejectReason:              w.RejectReason,
		CreatedAt:                 w.CreatedAt,
		UpdatedAt:                 w.UpdatedAt,
	}
	if !omitSubsiteFields && w.SourceType != service.WithdrawalSourceAffiliate {
		sid := w.SubsiteID
		sname := w.SubsiteName
		dto.SubsiteID = &sid
		dto.SubsiteName = &sname
	}
	return dto
}

func toUserSafeWithdrawalDTOs(items []service.SubsiteWithdrawalRequest, omitSubsiteFields bool) []userSafeWithdrawalDTO {
	out := make([]userSafeWithdrawalDTO, 0, len(items))
	for i := range items {
		out = append(out, *toUserSafeWithdrawalDTO(&items[i], omitSubsiteFields))
	}
	return out
}
