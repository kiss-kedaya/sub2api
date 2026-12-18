// Package solana implements a Free-RPC-safe Solana JSON-RPC client layered on
// top of cryptopay/rpc.Pool (inheriting SSRF-safe dialing, DNS pinning, EWMA
// latency ordering, and 429/5xx cooldown backoff) plus adaptive batch sizing
// for getMultipleAccounts and strict v1 transaction decoding.
package solana

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/rpc"
	solanago "github.com/gagliardetto/solana-go"
)

const (
	// Watched Solana SPL token mints (mainnet-beta, canonical Base58).
	USDTMint = "Es9vMFrzaCERmJfrF4H2FYD4KCoNkY11McCe8BenwNYB"
	USDCMint = "EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v"

	// DefaultMaxAccountsBatch is the standard Solana getMultipleAccounts cap.
	DefaultMaxAccountsBatch = 100
	// MidAccountsBatch is the first adaptive fallback step before 10.
	MidAccountsBatch = 20
	// MinAccountsBatch is the conservative floor accepted by strict free RPCs
	// such as solana-rpc.publicnode.com (which returns HTTP 403 on >=50).
	MinAccountsBatch = 10

	// AdaptiveBatchLimitTTL is how long a reduced per-endpoint batch cap stays
	// cached before retrying larger batches.
	AdaptiveBatchLimitTTL = 10 * time.Minute

	// DefaultCommitment is finalized for deposit crediting and sweep settlement.
	DefaultCommitment = "finalized"

	// MaxSupportedTransactionVersion MUST be 1 because Solana mainnet carries v1 txs.
	MaxSupportedTransactionVersion = 1

	// TokenProgramID is the classic SPL Token Program ID (canonical Base58).
	TokenProgramID = "TokenkegQfeZyiNwAJbNbGKPFXCWuBvf9Ss623VQ5DA"

	// SPLTokenAmountOffset / Length target the little-endian u64 amount field
	// inside the 165-byte SPL Token Account layout: [0:32] mint, [32:64] owner,
	// [64:72] amount, [108] AccountState (0=Uninitialized, 1=Initialized, 2=Frozen).
	SPLTokenAmountOffset     = 64
	SPLTokenAmountLength     = 8
	SPLTokenStateOffset      = 108
	SPLTokenStateFrozen      = 2
	SPLTokenSweepSliceOffset = 64
	SPLTokenSweepSliceLength = 45 // covers [64..108] inclusive (amount + delegate + state)
)

var (
	usdtMintPubkey = solanago.MustPublicKeyFromBase58(USDTMint)
	usdcMintPubkey = solanago.MustPublicKeyFromBase58(USDCMint)
)

// DeriveATA computes the canonical Associated Token Account address locally
// with zero RPC calls.
func DeriveATA(ownerAddr, mintAddr string) (string, error) {
	owner, err := solanago.PublicKeyFromBase58(strings.TrimSpace(ownerAddr))
	if err != nil || owner.IsZero() {
		return "", fmt.Errorf("invalid solana owner address")
	}
	var mint solanago.PublicKey
	switch strings.TrimSpace(mintAddr) {
	case USDTMint:
		mint = usdtMintPubkey
	case USDCMint:
		mint = usdcMintPubkey
	default:
		mint, err = solanago.PublicKeyFromBase58(strings.TrimSpace(mintAddr))
		if err != nil || mint.IsZero() {
			return "", fmt.Errorf("invalid solana mint address")
		}
	}
	ata, _, err := solanago.FindAssociatedTokenAddress(owner, mint)
	if err != nil {
		return "", fmt.Errorf("derive associated token address: %w", err)
	}
	return ata.String(), nil
}

// DataSlice restricts account data bytes returned by getMultipleAccounts.
type DataSlice struct {
	Offset int `json:"offset"`
	Length int `json:"length"`
}

// MultipleAccountsOptions configures getMultipleAccounts calls.
type MultipleAccountsOptions struct {
	Commitment string
	DataSlice  *DataSlice
}

// AccountInfo is one account slot returned by getMultipleAccounts (nil if absent).
type AccountInfo struct {
	Lamports   uint64          `json:"lamports"`
	Owner      string          `json:"owner"`
	Data       json.RawMessage `json:"data"`
	Executable bool            `json:"executable"`
	RentEpoch  uint64          `json:"rentEpoch"`
}

// RawData decodes the base64 account data tuple ["<b64>", "base64"].
func (a *AccountInfo) RawData() ([]byte, error) {
	if a == nil || len(a.Data) == 0 {
		return nil, nil
	}
	var tuple []string
	if err := json.Unmarshal(a.Data, &tuple); err != nil {
		return nil, fmt.Errorf("decode account data tuple: %w", err)
	}
	if len(tuple) == 0 || tuple[0] == "" {
		return nil, nil
	}
	return base64.StdEncoding.DecodeString(tuple[0])
}

// DecodeSPLTokenAmount extracts the raw uint64 SPL token balance from an
// AccountInfo queried either with DataSlice{64, 8} or full account data.
// Returns (0, false) if the account does not exist or is not owned by the SPL
// Token Program.
func DecodeSPLTokenAmount(info *AccountInfo) (uint64, bool) {
	if info == nil {
		return 0, false
	}
	if info.Owner != solanago.TokenProgramID.String() {
		return 0, false
	}
	raw, err := info.RawData()
	if err != nil {
		return 0, false
	}
	if len(raw) == SPLTokenAmountLength {
		return binary.LittleEndian.Uint64(raw), true
	}
	if len(raw) >= SPLTokenAmountOffset+SPLTokenAmountLength {
		return binary.LittleEndian.Uint64(raw[SPLTokenAmountOffset : SPLTokenAmountOffset+SPLTokenAmountLength]), true
	}
	return 0, false
}

// DecodeSPLTokenAccountForSweep extracts both the raw uint64 SPL token balance
// and whether the token account is frozen (SPL AccountState byte at offset 108
// equals 2). Supports full 165-byte account data as well as
// DataSlice{Offset: 64, Length: 45} (and falls back gracefully for 8-byte
// amount-only slices).
func DecodeSPLTokenAccountForSweep(info *AccountInfo) (amount uint64, frozen bool, ok bool) {
	if info == nil || info.Owner != TokenProgramID {
		return 0, false, false
	}
	raw, err := info.RawData()
	if err != nil {
		return 0, false, false
	}
	switch {
	case len(raw) >= SPLTokenStateOffset+1:
		return binary.LittleEndian.Uint64(raw[SPLTokenAmountOffset : SPLTokenAmountOffset+SPLTokenAmountLength]),
			raw[SPLTokenStateOffset] == SPLTokenStateFrozen, true
	case len(raw) == SPLTokenSweepSliceLength:
		return binary.LittleEndian.Uint64(raw[:SPLTokenAmountLength]),
			raw[SPLTokenStateOffset-SPLTokenSweepSliceOffset] == SPLTokenStateFrozen, true
	case len(raw) == SPLTokenAmountLength:
		return binary.LittleEndian.Uint64(raw), false, true
	default:
		return 0, false, false
	}
}

// SignaturesOptions configures getSignaturesForAddress.
type SignaturesOptions struct {
	Limit      int
	Before     string
	Until      string
	Commitment string
}

// SignatureInfo is one entry returned by getSignaturesForAddress.
type SignatureInfo struct {
	Signature          string `json:"signature"`
	Slot               uint64 `json:"slot"`
	Err                any    `json:"err"`
	BlockTime          *int64 `json:"blockTime"`
	ConfirmationStatus string `json:"confirmationStatus"`
}

// BlockhashResult is the response value of getLatestBlockhash.
type BlockhashResult struct {
	Blockhash            string `json:"blockhash"`
	LastValidBlockHeight uint64 `json:"lastValidBlockHeight"`
}

// SignatureStatus is one entry of getSignatureStatuses.
type SignatureStatus struct {
	Slot               uint64  `json:"slot"`
	Confirmations      *uint64 `json:"confirmations"`
	Err                any     `json:"err"`
	ConfirmationStatus string  `json:"confirmationStatus"`
}

// TransactionResult is the jsonParsed response of getTransaction.
type TransactionResult struct {
	Slot        uint64           `json:"slot"`
	BlockTime   *int64           `json:"blockTime"`
	Meta        *TransactionMeta `json:"meta"`
	Transaction ParsedTxEnvelope `json:"transaction"`
}

// TransactionMeta holds pre/post lamport and SPL token balances plus execution error.
type TransactionMeta struct {
	Err               any            `json:"err"`
	Fee               uint64         `json:"fee"`
	PreBalances       []uint64       `json:"preBalances"`
	PostBalances      []uint64       `json:"postBalances"`
	PreTokenBalances  []TokenBalance `json:"preTokenBalances"`
	PostTokenBalances []TokenBalance `json:"postTokenBalances"`
}

// TokenBalance is one entry in meta.preTokenBalances / meta.postTokenBalances.
type TokenBalance struct {
	AccountIndex  int           `json:"accountIndex"`
	Mint          string        `json:"mint"`
	Owner         string        `json:"owner"`
	ProgramID     string        `json:"programId"`
	UITokenAmount UITokenAmount `json:"uiTokenAmount"`
}

// UITokenAmount holds exact base-unit token strings and decimals.
type UITokenAmount struct {
	Amount         string `json:"amount"`
	Decimals       int    `json:"decimals"`
	UIAmountString string `json:"uiAmountString"`
}

// ParsedTxEnvelope holds transaction signatures and parsed message.
type ParsedTxEnvelope struct {
	Signatures []string        `json:"signatures"`
	Message    ParsedTxMessage `json:"message"`
}

// ParsedTxMessage holds account keys, recent blockhash and instructions.
type ParsedTxMessage struct {
	AccountKeys     []ParsedAccountKey  `json:"accountKeys"`
	RecentBlockhash string              `json:"recentBlockhash"`
	Instructions    []ParsedInstruction `json:"instructions"`
}

// ParsedAccountKey handles both jsonParsed objects and legacy string keys.
type ParsedAccountKey struct {
	Pubkey   string `json:"pubkey"`
	Signer   bool   `json:"signer"`
	Writable bool   `json:"writable"`
	Source   string `json:"source,omitempty"`
}

// UnmarshalJSON accepts both {"pubkey":"...","signer":true} and plain "...".
func (k *ParsedAccountKey) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) > 0 && trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return err
		}
		k.Pubkey = s
		return nil
	}
	type alias ParsedAccountKey
	var a alias
	if err := json.Unmarshal(trimmed, &a); err != nil {
		return err
	}
	*k = ParsedAccountKey(a)
	return nil
}

// ParsedInstruction represents one top-level instruction in jsonParsed encoding.
type ParsedInstruction struct {
	Program   string          `json:"program,omitempty"`
	ProgramID string          `json:"programId,omitempty"`
	Parsed    json.RawMessage `json:"parsed,omitempty"`
}

type batchLimitEntry struct {
	limit   int
	expires time.Time
}

// Client executes Solana JSON-RPC requests through an existing *rpc.Pool.
type Client struct {
	pool     *rpc.Pool
	maxBatch int
	now      func() time.Time

	mu          sync.Mutex
	batchLimits map[string]batchLimitEntry
}

// NewClient wraps pool with Solana JSON-RPC methods and adaptive batch sizing.
func NewClient(pool *rpc.Pool) *Client {
	return &Client{
		pool:        pool,
		maxBatch:    DefaultMaxAccountsBatch,
		now:         time.Now,
		batchLimits: make(map[string]batchLimitEntry),
	}
}

// Pool returns the underlying *rpc.Pool.
func (c *Client) Pool() *rpc.Pool {
	if c == nil {
		return nil
	}
	return c.pool
}

// SetMaxBatch overrides the starting getMultipleAccounts batch size (clamped to [10, 100]).
func (c *Client) SetMaxBatch(n int) {
	if c == nil {
		return
	}
	if n < MinAccountsBatch {
		n = MinAccountsBatch
	}
	if n > DefaultMaxAccountsBatch {
		n = DefaultMaxAccountsBatch
	}
	c.mu.Lock()
	c.maxBatch = n
	c.mu.Unlock()
}

// CachedBatchLimit returns the active adaptive batch cap for endpoint, or the
// default starting batch size when no reduction is cached or it has expired.
func (c *Client) CachedBatchLimit(endpoint string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	base := c.maxBatch
	if base <= 0 {
		base = DefaultMaxAccountsBatch
	}
	entry, ok := c.batchLimits[endpoint]
	if !ok {
		return base
	}
	if !c.now().Before(entry.expires) {
		delete(c.batchLimits, endpoint)
		return base
	}
	if entry.limit < base {
		return entry.limit
	}
	return base
}

func (c *Client) reduceBatchLimit(endpoint string, failedBatch int) (int, bool) {
	if failedBatch <= MinAccountsBatch {
		return MinAccountsBatch, false
	}
	next := MinAccountsBatch
	if failedBatch > MidAccountsBatch {
		next = MidAccountsBatch
	}
	c.mu.Lock()
	if c.batchLimits == nil {
		c.batchLimits = make(map[string]batchLimitEntry)
	}
	c.batchLimits[endpoint] = batchLimitEntry{
		limit:   next,
		expires: c.now().Add(AdaptiveBatchLimitTTL),
	}
	c.mu.Unlock()
	return next, true
}

func isAdaptiveBatchReject(err error) bool {
	var failure *rpc.Failure
	if !errors.As(err, &failure) {
		return false
	}
	if failure.Kind == "http" {
		switch failure.HTTPStatus {
		case http.StatusBadRequest, http.StatusForbidden, http.StatusRequestEntityTooLarge:
			return true
		}
	}
	if failure.Kind == "remote" {
		switch failure.RPCCode {
		case -32602, -32005:
			return true
		}
		lowered := strings.ToLower(failure.Message)
		if strings.Contains(lowered, "too many") ||
			strings.Contains(lowered, "batch") ||
			strings.Contains(lowered, "max") ||
			strings.Contains(lowered, "limit") {
			return true
		}
	}
	return false
}

func commitmentOrDefault(c string) string {
	trimmed := strings.TrimSpace(c)
	if trimmed == "" {
		return DefaultCommitment
	}
	return trimmed
}

// GetSlot returns the current slot at commitment (default finalized).
func (c *Client) GetSlot(ctx context.Context, commitment string) (uint64, error) {
	if c == nil || c.pool == nil {
		return 0, fmt.Errorf("solana rpc pool unavailable")
	}
	raw, err := c.pool.Call(ctx, "getSlot", []any{
		map[string]any{"commitment": commitmentOrDefault(commitment)},
	})
	if err != nil {
		return 0, err
	}
	var slot uint64
	if err := json.Unmarshal(raw, &slot); err != nil {
		return 0, fmt.Errorf("decode getSlot: %w", err)
	}
	return slot, nil
}

// GetBlockHeight returns the current block height at commitment (default finalized).
func (c *Client) GetBlockHeight(ctx context.Context, commitment string) (uint64, error) {
	if c == nil || c.pool == nil {
		return 0, fmt.Errorf("solana rpc pool unavailable")
	}
	raw, err := c.pool.Call(ctx, "getBlockHeight", []any{
		map[string]any{"commitment": commitmentOrDefault(commitment)},
	})
	if err != nil {
		return 0, err
	}
	var height uint64
	if err := json.Unmarshal(raw, &height); err != nil {
		return 0, fmt.Errorf("decode getBlockHeight: %w", err)
	}
	return height, nil
}

// GetBalance returns the lamport balance of pubkey at commitment.
func (c *Client) GetBalance(ctx context.Context, pubkey, commitment string) (uint64, error) {
	if c == nil || c.pool == nil {
		return 0, fmt.Errorf("solana rpc pool unavailable")
	}
	raw, err := c.pool.Call(ctx, "getBalance", []any{
		strings.TrimSpace(pubkey),
		map[string]any{"commitment": commitmentOrDefault(commitment)},
	})
	if err != nil {
		return 0, err
	}
	var resp struct {
		Value uint64 `json:"value"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return 0, fmt.Errorf("decode getBalance: %w", err)
	}
	return resp.Value, nil
}

// GetMultipleAccounts queries account states with automatic per-endpoint
// adaptive batching (100 -> 20 -> 10, cached for 10 minutes on 403/400/413
// without triggering auth cooldown on strict free RPC endpoints).
func (c *Client) GetMultipleAccounts(ctx context.Context, pubkeys []string, opts MultipleAccountsOptions) ([]*AccountInfo, error) {
	if c == nil || c.pool == nil {
		return nil, fmt.Errorf("solana rpc pool unavailable")
	}
	if len(pubkeys) == 0 {
		return nil, nil
	}
	out := make([]*AccountInfo, len(pubkeys))
	cfgObj := map[string]any{
		"encoding":   "base64",
		"commitment": commitmentOrDefault(opts.Commitment),
	}
	if opts.DataSlice != nil {
		cfgObj["dataSlice"] = map[string]int{
			"offset": opts.DataSlice.Offset,
			"length": opts.DataSlice.Length,
		}
	}

	offset := 0
	for offset < len(pubkeys) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		endpoints, err := c.pool.OrderedEndpoints()
		if err != nil {
			return nil, err
		}
		var lastErr error
		chunkDone := false
		for _, endpoint := range endpoints {
			for offset < len(pubkeys) {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				limit := c.CachedBatchLimit(endpoint)
				end := offset + limit
				if end > len(pubkeys) {
					end = len(pubkeys)
				}
				chunk := pubkeys[offset:end]
				started := time.Now()
				raw, callErr := c.pool.CallSingle(ctx, endpoint, "getMultipleAccounts", []any{chunk, cfgObj})
				if callErr != nil {
					if len(chunk) > MinAccountsBatch && isAdaptiveBatchReject(callErr) {
						if _, shrunk := c.reduceBatchLimit(endpoint, len(chunk)); shrunk {
							// Retry seamlessly on the same endpoint with smaller batch size,
							// deliberately NOT putting a strict free RPC into auth cooldown.
							continue
						}
					}
					c.pool.RecordEndpointFailure(endpoint, callErr)
					lastErr = callErr
					break
				}
				var resp struct {
					Value []*AccountInfo `json:"value"`
				}
				if decErr := json.Unmarshal(raw, &resp); decErr != nil || len(resp.Value) != len(chunk) {
					respErr := &rpc.Failure{Kind: "response"}
					c.pool.RecordEndpointFailure(endpoint, respErr)
					lastErr = respErr
					break
				}
				c.pool.RecordEndpointSuccess(endpoint, time.Since(started))
				copy(out[offset:end], resp.Value)
				offset = end
				chunkDone = true
			}
			if offset >= len(pubkeys) {
				break
			}
		}
		if !chunkDone && offset < len(pubkeys) {
			if lastErr != nil {
				return nil, fmt.Errorf("all rpc endpoints failed: %w", lastErr)
			}
			return nil, fmt.Errorf("all rpc endpoints failed")
		}
	}
	return out, nil
}

// GetSignaturesForAddress lists recent transaction signatures involving address.
func (c *Client) GetSignaturesForAddress(ctx context.Context, address string, opts SignaturesOptions) ([]SignatureInfo, error) {
	if c == nil || c.pool == nil {
		return nil, fmt.Errorf("solana rpc pool unavailable")
	}
	cfgObj := map[string]any{
		"commitment": commitmentOrDefault(opts.Commitment),
	}
	if opts.Limit > 0 {
		cfgObj["limit"] = opts.Limit
	}
	if s := strings.TrimSpace(opts.Before); s != "" {
		cfgObj["before"] = s
	}
	if s := strings.TrimSpace(opts.Until); s != "" {
		cfgObj["until"] = s
	}
	raw, err := c.pool.Call(ctx, "getSignaturesForAddress", []any{strings.TrimSpace(address), cfgObj})
	if err != nil {
		return nil, err
	}
	var out []SignatureInfo
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("decode getSignaturesForAddress: %w", err)
	}
	return out, nil
}

// GetTransaction fetches a parsed transaction. Always sets
// maxSupportedTransactionVersion: 1 because Solana mainnet carries v1 txs.
// Returns (nil, nil) when the node reports JSON null (not found yet).
func (c *Client) GetTransaction(ctx context.Context, signature, commitment string) (*TransactionResult, error) {
	if c == nil || c.pool == nil {
		return nil, fmt.Errorf("solana rpc pool unavailable")
	}
	cfgObj := map[string]any{
		"encoding":                       "jsonParsed",
		"commitment":                     commitmentOrDefault(commitment),
		"maxSupportedTransactionVersion": MaxSupportedTransactionVersion,
	}
	raw, err := c.pool.Call(ctx, "getTransaction", []any{strings.TrimSpace(signature), cfgObj})
	if err != nil {
		return nil, err
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	var out TransactionResult
	if err := json.Unmarshal(trimmed, &out); err != nil {
		return nil, fmt.Errorf("decode getTransaction: %w", err)
	}
	wantSig := strings.TrimSpace(signature)
	if len(out.Transaction.Signatures) == 0 || strings.TrimSpace(out.Transaction.Signatures[0]) != wantSig {
		return nil, &rpc.Failure{Kind: "response"}
	}
	return &out, nil
}

// GetLatestBlockhash fetches a fresh blockhash and its lastValidBlockHeight.
func (c *Client) GetLatestBlockhash(ctx context.Context, commitment string) (*BlockhashResult, error) {
	if c == nil || c.pool == nil {
		return nil, fmt.Errorf("solana rpc pool unavailable")
	}
	raw, err := c.pool.Call(ctx, "getLatestBlockhash", []any{
		map[string]any{"commitment": commitmentOrDefault(commitment)},
	})
	if err != nil {
		return nil, err
	}
	var resp struct {
		Value BlockhashResult `json:"value"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, fmt.Errorf("decode getLatestBlockhash: %w", err)
	}
	if strings.TrimSpace(resp.Value.Blockhash) == "" || resp.Value.LastValidBlockHeight == 0 {
		return nil, &rpc.Failure{Kind: "response"}
	}
	return &resp.Value, nil
}

// GetSignatureStatuses checks confirmation status for one or more signatures.
func (c *Client) GetSignatureStatuses(ctx context.Context, signatures []string, searchHistory bool) ([]*SignatureStatus, error) {
	if c == nil || c.pool == nil {
		return nil, fmt.Errorf("solana rpc pool unavailable")
	}
	if len(signatures) == 0 {
		return nil, nil
	}
	raw, err := c.pool.Call(ctx, "getSignatureStatuses", []any{
		signatures,
		map[string]any{"searchTransactionHistory": searchHistory},
	})
	if err != nil {
		return nil, err
	}
	var resp struct {
		Value []*SignatureStatus `json:"value"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil || len(resp.Value) != len(signatures) {
		return nil, &rpc.Failure{Kind: "response"}
	}
	return resp.Value, nil
}

// SendTransaction broadcasts a signed base64-encoded Solana transaction.
func (c *Client) SendTransaction(ctx context.Context, encodedBase64Tx string, skipPreflight bool) (string, error) {
	if c == nil || c.pool == nil {
		return "", fmt.Errorf("solana rpc pool unavailable")
	}
	cfgObj := map[string]any{
		"encoding":            "base64",
		"skipPreflight":       skipPreflight,
		"preflightCommitment": "confirmed",
		"maxRetries":          0,
	}
	raw, err := c.pool.Call(ctx, "sendTransaction", []any{strings.TrimSpace(encodedBase64Tx), cfgObj})
	if err != nil {
		return "", err
	}
	var sig string
	if err := json.Unmarshal(raw, &sig); err != nil {
		return "", fmt.Errorf("decode sendTransaction signature: %w", err)
	}
	return strings.TrimSpace(sig), nil
}
