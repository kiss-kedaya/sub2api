package cryptopay

import (
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/scanner"
)

func isSolanaChainOrFamily(chainOrFamily string) bool {
	return strings.EqualFold(strings.TrimSpace(chainOrFamily), ChainSolana)
}

// NormalizeAddress canonicalizes an address for its chain or family.
// EVM hex addresses are lowercased; Solana Base58 addresses are case-sensitive
// and MUST be preserved verbatim after trimming whitespace.
func NormalizeAddress(chainOrFamily, addr string) string {
	trimmed := strings.TrimSpace(addr)
	if trimmed == "" {
		return ""
	}
	if isSolanaChainOrFamily(chainOrFamily) {
		return trimmed
	}
	return strings.ToLower(trimmed)
}

// NormalizeTxHash canonicalizes a transaction identifier for its chain.
// EVM tx hashes are hex and lowercased; Solana Base58 signatures are
// case-sensitive and MUST never be lowercased.
func NormalizeTxHash(chain, txHash string) string {
	trimmed := strings.TrimSpace(txHash)
	if trimmed == "" {
		return ""
	}
	if isSolanaChainOrFamily(chain) {
		return trimmed
	}
	return strings.ToLower(trimmed)
}

// NormalizeToken canonicalizes a token identifier (contract/mint or "native").
// Solana SPL mints are case-sensitive Base58 pubkeys and are preserved verbatim.
func NormalizeToken(chain, token string) string {
	trimmed := strings.TrimSpace(token)
	if trimmed == "" {
		return ""
	}
	if strings.EqualFold(trimmed, scanner.NativeToken) {
		return scanner.NativeToken
	}
	if isSolanaChainOrFamily(chain) {
		return trimmed
	}
	return strings.ToLower(trimmed)
}

// EqualAddress compares two addresses using chain-appropriate case semantics.
func EqualAddress(chainOrFamily, a, b string) bool {
	return NormalizeAddress(chainOrFamily, a) == NormalizeAddress(chainOrFamily, b)
}

// EqualTxHash compares two transaction identifiers using chain-appropriate case semantics.
func EqualTxHash(chain, a, b string) bool {
	return NormalizeTxHash(chain, a) == NormalizeTxHash(chain, b)
}

// EqualToken compares two token identifiers using chain-appropriate case semantics.
func EqualToken(chain, a, b string) bool {
	return NormalizeToken(chain, a) == NormalizeToken(chain, b)
}
