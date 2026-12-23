package service

import (
	"github.com/Wei-Shaw/sub2api/internal/service/announcement"
	"github.com/Wei-Shaw/sub2api/internal/service/backup"
	"github.com/Wei-Shaw/sub2api/internal/service/captcha"
	"github.com/Wei-Shaw/sub2api/internal/service/email"
	subinvoice "github.com/Wei-Shaw/sub2api/internal/service/invoice"
	"github.com/Wei-Shaw/sub2api/internal/service/ticket"
)

// Minimal type/const/var aliases strictly required by backend/internal/repository/*
// (which is intentionally untouched in Wave 4D to avoid overlap with Wave 3B).
// All non-repository callers import internal/service/{backup,announcement,ticket,captcha,invoice,email}
// directly. Once Wave 3B lands, repository/* can switch its imports and delete this file.

// Backup aliases for internal/repository.
var DefaultCriticalExcludeTableData = backup.DefaultCriticalExcludeTableData

type (
	BackupDumpOptions        = backup.BackupDumpOptions
	DBDumper                 = backup.DBDumper
	ScopedDBDumper           = backup.ScopedDBDumper
	BackupObjectStore        = backup.BackupObjectStore
	BackupObjectStoreFactory = backup.BackupObjectStoreFactory
	BackupS3Config           = backup.BackupS3Config
)

// Announcement aliases for internal/repository.
const (
	AnnouncementStatusActive     = announcement.AnnouncementStatusActive
	AnnouncementStatusArchived   = announcement.AnnouncementStatusArchived
	AnnouncementNotifyModeSilent = announcement.AnnouncementNotifyModeSilent
	AnnouncementNotifyModePopup  = announcement.AnnouncementNotifyModePopup
)

var ErrAnnouncementNotFound = announcement.ErrAnnouncementNotFound

type (
	Announcement               = announcement.Announcement
	AnnouncementListFilters    = announcement.AnnouncementListFilters
	AnnouncementActiveScope    = announcement.AnnouncementActiveScope
	AnnouncementRepository     = announcement.AnnouncementRepository
	AnnouncementReadRepository = announcement.AnnouncementReadRepository
)

// Ticket aliases for internal/repository.
const (
	TicketMessagePageSize              = ticket.TicketMessagePageSize
	TicketMaxPendingAttachmentsPerUser = ticket.TicketMaxPendingAttachmentsPerUser
	TicketImageOnlyContent             = ticket.TicketImageOnlyContent
	DefaultTicketMinCreateBalance      = ticket.DefaultTicketMinCreateBalance
	MaxTicketMinCreateBalance          = ticket.MaxTicketMinCreateBalance
	DefaultTicketDailyLimit            = ticket.DefaultTicketDailyLimit
	MaxTicketDailyLimit                = ticket.MaxTicketDailyLimit
)

var (
	TicketDailyLimitError       = ticket.DailyLimitError
	TicketDailyLimitFromContext = ticket.TicketDailyLimitFromContext
	WithTicketDailyLimit        = ticket.WithTicketDailyLimit
	ErrTicketNotFound           = ticket.ErrTicketNotFound
	ErrTicketClosed             = ticket.ErrTicketClosed
	ErrTicketClientConflict     = ticket.ErrTicketClientConflict
	ErrTicketDailyLimit         = ticket.ErrTicketDailyLimit
	ErrTicketRateLimit          = ticket.ErrTicketRateLimit
	ErrTicketReadCursor         = ticket.ErrTicketReadCursor
	ErrTicketMessageNotFound    = ticket.ErrTicketMessageNotFound
	ErrTicketAttachmentNotFound = ticket.ErrTicketAttachmentNotFound
	ErrTicketAttachmentInvalid  = ticket.ErrTicketAttachmentInvalid
)

type (
	Ticket                      = ticket.Ticket
	TicketMessage               = ticket.TicketMessage
	TicketDetail                = ticket.TicketDetail
	TicketRequester             = ticket.TicketRequester
	TicketStats                 = ticket.TicketStats
	TicketActor                 = ticket.TicketActor
	TicketFilter                = ticket.TicketFilter
	TicketStatsFilter           = ticket.TicketStatsFilter
	ScopedTicketStatsRepository = ticket.ScopedTicketStatsRepository
	CreateTicketInput           = ticket.CreateTicketInput
	AdminCreateTicketInput      = ticket.AdminCreateTicketInput
	ReplyTicketInput            = ticket.ReplyTicketInput
	UpdateTicketInput           = ticket.UpdateTicketInput
	TicketChange                = ticket.TicketChange
	TicketRepository            = ticket.TicketRepository
	TicketAttachment            = ticket.TicketAttachment
	TicketAttachmentContent     = ticket.TicketAttachmentContent
	UploadTicketAttachmentInput = ticket.UploadTicketAttachmentInput
	TicketAttachmentRecord      = ticket.TicketAttachmentRecord
	TicketService               = ticket.TicketService
)

// Captcha aliases for internal/repository.
type (
	TurnstileVerifier            = captcha.TurnstileVerifier
	TurnstileVerifyResponse      = captcha.TurnstileVerifyResponse
	AliyunCaptchaCredentials     = captcha.AliyunCaptchaCredentials
	AliyunCaptchaVerifyResult    = captcha.AliyunCaptchaVerifyResult
	AliyunCaptchaAPIError        = captcha.AliyunCaptchaAPIError
	AliyunCaptchaVerifier        = captcha.AliyunCaptchaVerifier
	TencentCaptchaProof          = captcha.TencentCaptchaProof
	TencentCaptchaCredentials    = captcha.TencentCaptchaCredentials
	TencentCaptchaVerifyResponse = captcha.TencentCaptchaVerifyResponse
	TencentCaptchaVerifier       = captcha.TencentCaptchaVerifier
)

// Invoice aliases for internal/repository.
const (
	InvoiceStatusPendingReview               = subinvoice.InvoiceStatusPendingReview
	InvoiceStatusSubmitting                  = subinvoice.InvoiceStatusSubmitting
	InvoiceStatusQueued                      = subinvoice.InvoiceStatusQueued
	InvoiceStatusUnknown                     = subinvoice.InvoiceStatusUnknown
	InvoiceStatusPending                     = subinvoice.InvoiceStatusPending
	InvoiceStatusCompleted                   = subinvoice.InvoiceStatusCompleted
	InvoiceStatusRejected                    = subinvoice.InvoiceStatusRejected
	InvoiceStatusCancelled                   = subinvoice.InvoiceStatusCancelled
	InvoiceRedFlushNone                      = subinvoice.InvoiceRedFlushNone
	InvoiceRedFlushCompleted                 = subinvoice.InvoiceRedFlushCompleted
	SettingKeyInvoiceEnabled                 = subinvoice.SettingKeyInvoiceEnabled
	SettingKeyInvoiceAPIBaseURL              = subinvoice.SettingKeyInvoiceAPIBaseURL
	SettingKeyInvoiceDefaultItem             = subinvoice.SettingKeyInvoiceDefaultItem
	SettingKeyInvoiceAutoApproveEnabled      = subinvoice.SettingKeyInvoiceAutoApproveEnabled
	SettingKeyInvoiceAutoApproveMaxAmountCNY = subinvoice.SettingKeyInvoiceAutoApproveMaxAmountCNY
	MaxOrdersPerInvoiceRequest               = subinvoice.MaxOrdersPerInvoiceRequest
)

var (
	ErrInvoiceDisabled                            = subinvoice.ErrInvoiceDisabled
	ErrInvoiceOrderAlreadyUsed                    = subinvoice.ErrInvoiceOrderAlreadyUsed
	ErrInvoiceIdempConflict                       = subinvoice.ErrInvoiceIdempConflict
	ErrRedeemTypeUnsupported                      = subinvoice.ErrRedeemTypeUnsupported
	ComputeInvoiceFee                             = subinvoice.ComputeInvoiceFee
	ComputeInvoiceFeeWithOptions                  = subinvoice.ComputeInvoiceFeeWithOptions
	InvoiceCurrencyFromSnapshotJSON               = subinvoice.InvoiceCurrencyFromSnapshotJSON
	InvoiceCurrencyFromSnapshotJSONForChannel     = subinvoice.InvoiceCurrencyFromSnapshotJSONForChannel
	IsDomesticCNYPaymentChannel                   = subinvoice.IsDomesticCNYPaymentChannel
	IsInvoiceEligiblePaymentChannel               = subinvoice.IsInvoiceEligiblePaymentChannel
	SameInvoiceIdempotencyPayloadItems            = subinvoice.SameInvoiceIdempotencyPayloadItems
	SameInvoiceIdempotencyPayloadItemsWithOptions = subinvoice.SameInvoiceIdempotencyPayloadItemsWithOptions
	ValidateRedeemCodeForInvoice                  = subinvoice.ValidateRedeemCodeForInvoice
	IsScrubbedPaymentShadowCandidate              = subinvoice.IsScrubbedPaymentShadowCandidate
)

type (
	InvoiceRequestOrder             = subinvoice.InvoiceRequestOrder
	InvoiceRequestRedeemItem        = subinvoice.InvoiceRequestRedeemItem
	InvoiceRequest                  = subinvoice.InvoiceRequest
	OrderInvoiceSummary             = subinvoice.OrderInvoiceSummary
	InvoiceEligibleOrder            = subinvoice.InvoiceEligibleOrder
	InvoiceEligibleRedeemCode       = subinvoice.InvoiceEligibleRedeemCode
	InvoiceListParams               = subinvoice.InvoiceListParams
	InvoiceListResult               = subinvoice.InvoiceListResult
	CreateInvoiceRequestAtomicInput = subinvoice.CreateInvoiceRequestAtomicInput
	ApplyUpstreamStateInput         = subinvoice.ApplyUpstreamStateInput
	InvoiceRepository               = subinvoice.InvoiceRepository
	PaymentShadowRedeemFinder       = subinvoice.PaymentShadowRedeemFinder
	InvoiceConfigTxRepository       = subinvoice.InvoiceConfigTxRepository
	InvoiceConfigTxProvider         = subinvoice.InvoiceConfigTxProvider
	InvoiceActiveSampleReader       = subinvoice.InvoiceActiveSampleReader
	InvoiceSubsiteMetaEnricher      = subinvoice.InvoiceSubsiteMetaEnricher
	SettingCacheInvalidator         = subinvoice.SettingCacheInvalidator
	RedeemInvoiceBalanceRate        = subinvoice.RedeemInvoiceBalanceRate
)

// Email aliases for internal/repository.
const (
	EmailRelayProviderSMTP       = email.EmailRelayProviderSMTP
	EmailRelayProviderCloudflare = email.EmailRelayProviderCloudflare
)

var (
	IsValidCloudflareAccountID  = email.IsValidCloudflareAccountID
	NormalizeEmailRelayProvider = email.NormalizeEmailRelayProvider
)

type (
	EmailCache             = email.EmailCache
	VerificationCodeData   = email.VerificationCodeData
	PasswordResetTokenData = email.PasswordResetTokenData
	SMTPConfig             = email.SMTPConfig
)
