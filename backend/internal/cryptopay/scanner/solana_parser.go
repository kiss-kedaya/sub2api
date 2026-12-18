package scanner

import (
	"encoding/json"
	"math/big"
	"sort"
	"strings"
	"time"

	solrpc "github.com/Wei-Shaw/sub2api/internal/cryptopay/solana"
)

// SolanaOutflow represents a finalized balance decrease observed on a watched
// Solana deposit address, used by the outbound wallet security guard.
type SolanaOutflow struct {
	Signature string
	From      string
	To        string
	Token     string // NativeToken or SPL mint Base58
	Amount    *big.Int
	Slot      uint64
}

type solanaBalanceKey struct {
	owner string
	mint  string
}

type solanaTokenAgg struct {
	pre          *big.Int
	post         *big.Int
	accountIndex int
	hasIndex     bool
}

type solanaSystemTransfer struct {
	source      string
	destination string
	lamports    uint64
}

// ParseSolanaTransaction extracts deterministic inbound deposits (SPL USDT/USDC
// + native SOL) and outbound balance decreases from a finalized jsonParsed
// Solana transaction.
//
// Invariants:
//   - Only succeeds when tx != nil && tx.Meta != nil && tx.Meta.Err == nil.
//   - All Base58 addresses, mints, and tx signatures preserve exact casing.
//   - LogIndex is deterministic from transaction accountIndex:
//   - Native SOL deposit for accountKeys[i]: log_index = i*10
//   - SPL token deposit for token account at accountKeys[i]: log_index = i*10 + 1
//     This guarantees zero collision even when an exchange batch-pays multiple
//     users in a single Solana transaction, and ensures the HD scanner and
//     verify-tx produce identical (chain, tx_hash, log_index) keys.
//   - Native SOL deposits strictly exclude:
//   - Transactions where the deposit address itself is a signer (sweeps,
//     ATA closeAccount / rent reclaims, outbound sends);
//   - Transactions whose feePayer or sender is in ownWallets (Vault Hot Wallet,
//     HotWalletSolana, or another platform wallet);
//   - Self-transfers and closeAccount rent-reclaim destinations.
func ParseSolanaTransaction(
	tx *solrpc.TransactionResult,
	signature string,
	watchedMints map[string]int,
	watchNative bool,
	ownWallets map[string]struct{},
	watchedRecipients map[string]struct{},
) (deposits []Transfer, outflows []SolanaOutflow) {
	if tx == nil || tx.Meta == nil || tx.Meta.Err != nil {
		return nil, nil
	}
	if len(tx.Transaction.Signatures) == 0 {
		return nil, nil
	}
	txSig := strings.TrimSpace(tx.Transaction.Signatures[0])
	if txSig == "" {
		return nil, nil
	}
	sig := strings.TrimSpace(signature)
	if sig != "" && sig != txSig {
		return nil, nil
	}
	sig = txSig
	keys := tx.Transaction.Message.AccountKeys
	if len(keys) == 0 {
		return nil, nil
	}
	feePayer := strings.TrimSpace(keys[0].Pubkey)
	_, feePayerIsOwn := ownWallets[feePayer]
	blockHash := strings.TrimSpace(tx.Transaction.Message.RecentBlockhash)
	var blockTime time.Time
	if tx.BlockTime != nil && *tx.BlockTime > 0 {
		blockTime = time.Unix(*tx.BlockTime, 0).UTC()
	}

	// Inspect parsed instructions for explicit system transfers and closeAccount
	// rent-reclaim destinations. Only exclude closeAccount rent refunds when the
	// closed token account is owned by our own platform/deposit wallet (so
	// legitimate external wSOL unwrap deposits to a user's deposit address are
	// still credited).
	closeAccountOwnDests := make(map[string]struct{})
	systemTransfersByDest := make(map[string][]solanaSystemTransfer)
	for _, ix := range tx.Transaction.Message.Instructions {
		if len(ix.Parsed) == 0 {
			continue
		}
		var parsed struct {
			Type string          `json:"type"`
			Info json.RawMessage `json:"info"`
		}
		if json.Unmarshal(ix.Parsed, &parsed) != nil {
			continue
		}
		switch parsed.Type {
		case "closeAccount":
			var info struct {
				Account     string `json:"account"`
				Destination string `json:"destination"`
				Owner       string `json:"owner"`
			}
			if json.Unmarshal(parsed.Info, &info) == nil {
				dst := strings.TrimSpace(info.Destination)
				closeOwner := strings.TrimSpace(info.Owner)
				closedAcct := strings.TrimSpace(info.Account)
				if dst == "" {
					continue
				}
				_, closeOwnerIsOwn := ownWallets[closeOwner]
				_, closeOwnerIsWatched := watchedRecipients[closeOwner]
				isOwnClose := feePayerIsOwn ||
					(closeOwner != "" && (closeOwner == dst || closeOwnerIsOwn || closeOwnerIsWatched))
				if !isOwnClose && closeOwner == "" && closedAcct != "" {
					// Fallback for minimal closeAccount payloads lacking owner:
					// check whether the closed account is a canonical watched ATA of dst.
					for mint := range watchedMints {
						if ata, err := solrpc.DeriveATA(dst, mint); err == nil && ata == closedAcct {
							isOwnClose = true
							break
						}
					}
				}
				if isOwnClose {
					closeAccountOwnDests[dst] = struct{}{}
				}
			}
		case "transfer", "transferWithSeed":
			if ix.Program == "system" || ix.ProgramID == "11111111111111111111111111111111" {
				var info struct {
					Source      string `json:"source"`
					Destination string `json:"destination"`
					Lamports    uint64 `json:"lamports"`
				}
				if json.Unmarshal(parsed.Info, &info) == nil && info.Lamports > 0 {
					dst := strings.TrimSpace(info.Destination)
					src := strings.TrimSpace(info.Source)
					if dst != "" && src != "" {
						systemTransfersByDest[dst] = append(systemTransfersByDest[dst], solanaSystemTransfer{
							source:      src,
							destination: dst,
							lamports:    info.Lamports,
						})
					}
				}
			}
		}
	}

	// --- 1. SPL Token Balance Deltas (USDT / USDC) ---
	// allTokenAggs tracks every token balance per (owner, mint) to infer the
	// counterparty sender/receiver (exchanges frequently use auxiliary accounts).
	// canonicalATAAggs strictly restricts credited deposits and watched-owner
	// outflows to the canonical SPL Token Program Associated Token Account
	// (DeriveATA(owner, mint)), guaranteeing every credited SPL token is sweepable.
	allTokenAggs := make(map[solanaBalanceKey]*solanaTokenAgg)
	canonicalATAAggs := make(map[solanaBalanceKey]*solanaTokenAgg)
	ataCache := make(map[solanaBalanceKey]string)
	isCanonicalWatchedATA := func(b solrpc.TokenBalance, owner, mint string) bool {
		if b.AccountIndex < 0 || b.AccountIndex >= len(keys) {
			return false
		}
		if prog := strings.TrimSpace(b.ProgramID); prog != "" && prog != solrpc.TokenProgramID {
			return false
		}
		if _, watched := watchedMints[mint]; !watched {
			return false
		}
		if watchedRecipients != nil {
			if _, ok := watchedRecipients[owner]; !ok {
				return false
			}
		}
		k := solanaBalanceKey{owner: owner, mint: mint}
		expectedATA, cached := ataCache[k]
		if !cached {
			derived, err := solrpc.DeriveATA(owner, mint)
			if err != nil {
				ataCache[k] = ""
				return false
			}
			expectedATA = derived
			ataCache[k] = expectedATA
		}
		return expectedATA != "" && strings.TrimSpace(keys[b.AccountIndex].Pubkey) == expectedATA
	}
	getAgg := func(m map[solanaBalanceKey]*solanaTokenAgg, owner, mint string, acctIdx int) *solanaTokenAgg {
		k := solanaBalanceKey{owner: owner, mint: mint}
		agg := m[k]
		if agg == nil {
			agg = &solanaTokenAgg{pre: new(big.Int), post: new(big.Int)}
			m[k] = agg
		}
		if !agg.hasIndex || acctIdx < agg.accountIndex {
			agg.accountIndex = acctIdx
			agg.hasIndex = true
		}
		return agg
	}
	for _, b := range tx.Meta.PreTokenBalances {
		owner := strings.TrimSpace(b.Owner)
		mint := strings.TrimSpace(b.Mint)
		if owner == "" || mint == "" {
			continue
		}
		amt, ok := new(big.Int).SetString(strings.TrimSpace(b.UITokenAmount.Amount), 10)
		if !ok || amt.Sign() < 0 {
			continue
		}
		getAgg(allTokenAggs, owner, mint, b.AccountIndex).pre.Add(getAgg(allTokenAggs, owner, mint, b.AccountIndex).pre, amt)
		if isCanonicalWatchedATA(b, owner, mint) {
			agg := getAgg(canonicalATAAggs, owner, mint, b.AccountIndex)
			agg.pre.Add(agg.pre, amt)
		}
	}
	for _, b := range tx.Meta.PostTokenBalances {
		owner := strings.TrimSpace(b.Owner)
		mint := strings.TrimSpace(b.Mint)
		if owner == "" || mint == "" {
			continue
		}
		amt, ok := new(big.Int).SetString(strings.TrimSpace(b.UITokenAmount.Amount), 10)
		if !ok || amt.Sign() < 0 {
			continue
		}
		getAgg(allTokenAggs, owner, mint, b.AccountIndex).post.Add(getAgg(allTokenAggs, owner, mint, b.AccountIndex).post, amt)
		if isCanonicalWatchedATA(b, owner, mint) {
			agg := getAgg(canonicalATAAggs, owner, mint, b.AccountIndex)
			agg.post.Add(agg.post, amt)
		}
	}

	// Track primary senders (largest decrease) and receivers (largest increase) per mint.
	mintSenders := make(map[string]string)
	mintSenderMax := make(map[string]*big.Int)
	mintReceivers := make(map[string]string)
	mintReceiverMax := make(map[string]*big.Int)
	for k, agg := range allTokenAggs {
		diff := new(big.Int).Sub(agg.post, agg.pre)
		if diff.Sign() < 0 {
			dec := new(big.Int).Abs(diff)
			if prev := mintSenderMax[k.mint]; prev == nil || dec.Cmp(prev) > 0 {
				mintSenderMax[k.mint] = dec
				mintSenders[k.mint] = k.owner
			}
		} else if diff.Sign() > 0 {
			if prev := mintReceiverMax[k.mint]; prev == nil || diff.Cmp(prev) > 0 {
				mintReceiverMax[k.mint] = diff
				mintReceivers[k.mint] = k.owner
			}
		}
	}

	// Deterministic ordering by accountIndex for reproducible tests and logs.
	type aggEntry struct {
		key solanaBalanceKey
		agg *solanaTokenAgg
	}
	sortedTokenAggs := make([]aggEntry, 0, len(canonicalATAAggs))
	for k, agg := range canonicalATAAggs {
		sortedTokenAggs = append(sortedTokenAggs, aggEntry{key: k, agg: agg})
	}
	sort.Slice(sortedTokenAggs, func(i, j int) bool {
		if sortedTokenAggs[i].agg.accountIndex != sortedTokenAggs[j].agg.accountIndex {
			return sortedTokenAggs[i].agg.accountIndex < sortedTokenAggs[j].agg.accountIndex
		}
		if sortedTokenAggs[i].key.owner != sortedTokenAggs[j].key.owner {
			return sortedTokenAggs[i].key.owner < sortedTokenAggs[j].key.owner
		}
		return sortedTokenAggs[i].key.mint < sortedTokenAggs[j].key.mint
	})

	for _, item := range sortedTokenAggs {
		owner := item.key.owner
		mint := item.key.mint
		if _, watched := watchedMints[mint]; !watched {
			continue
		}
		if watchedRecipients != nil {
			if _, ok := watchedRecipients[owner]; !ok {
				continue
			}
		}
		delta := new(big.Int).Sub(item.agg.post, item.agg.pre)
		if delta.Sign() > 0 {
			fromAddr := mintSenders[mint]
			if fromAddr == "" {
				fromAddr = feePayer
			}
			if fromAddr == owner {
				continue
			}
			if _, isOwn := ownWallets[fromAddr]; isOwn {
				continue
			}
			deposits = append(deposits, Transfer{
				Chain:          "solana",
				TxHash:         sig,
				LogIndex:       item.agg.accountIndex*10 + 1,
				From:           fromAddr,
				To:             owner,
				Token:          mint,
				Amount:         delta,
				BlockNumber:    tx.Slot,
				BlockHash:      blockHash,
				BlockTimestamp: blockTime,
			})
		} else if delta.Sign() < 0 {
			toAddr := mintReceivers[mint]
			outflows = append(outflows, SolanaOutflow{
				Signature: sig,
				From:      owner,
				To:        toAddr,
				Token:     mint,
				Amount:    new(big.Int).Abs(delta),
				Slot:      tx.Slot,
			})
		}
	}

	// --- 2. Native SOL Balance Deltas ---
	if watchNative && len(tx.Meta.PreBalances) == len(keys) && len(tx.Meta.PostBalances) == len(keys) {
		var primarySOLSender string
		var primarySOLSenderDec uint64
		var primarySOLReceiver string
		var primarySOLReceiverInc uint64
		anyOwnDecreased := false

		for i, k := range keys {
			pk := strings.TrimSpace(k.Pubkey)
			pre := tx.Meta.PreBalances[i]
			post := tx.Meta.PostBalances[i]
			if post < pre {
				dec := pre - post
				if _, isOwn := ownWallets[pk]; isOwn {
					anyOwnDecreased = true
				}
				if dec > primarySOLSenderDec {
					primarySOLSenderDec = dec
					primarySOLSender = pk
				}
			} else if post > pre {
				inc := post - pre
				if inc > primarySOLReceiverInc {
					primarySOLReceiverInc = inc
					primarySOLReceiver = pk
				}
			}
		}

		for i, k := range keys {
			pk := strings.TrimSpace(k.Pubkey)
			if pk == "" {
				continue
			}
			if watchedRecipients != nil {
				if _, ok := watchedRecipients[pk]; !ok {
					continue
				}
			}
			pre := tx.Meta.PreBalances[i]
			post := tx.Meta.PostBalances[i]
			if post > pre {
				delta := post - pre
				// Strict exclusions:
				// 1. Deposit address signed the transaction (sweep / ATA close / outbound op).
				// 2. Fee payer is our Vault Hot Wallet or HotWalletSolana.
				// 3. Account received ATA closeAccount rent refund.
				if k.Signer || feePayerIsOwn {
					continue
				}
				if _, isRentReclaim := closeAccountOwnDests[pk]; isRentReclaim {
					continue
				}
				fromAddr := ""
				if explicit := systemTransfersByDest[pk]; len(explicit) > 0 {
					// If an explicit system transfer from an own wallet funded this address, exclude!
					excludedOwn := false
					for _, st := range explicit {
						if _, isOwn := ownWallets[st.source]; isOwn || st.source == pk {
							excludedOwn = true
							break
						}
					}
					if excludedOwn {
						continue
					}
					fromAddr = explicit[0].source
				} else {
					if anyOwnDecreased {
						continue
					}
					fromAddr = primarySOLSender
					if fromAddr == "" {
						fromAddr = feePayer
					}
				}
				if fromAddr == "" || fromAddr == pk {
					continue
				}
				if _, isOwn := ownWallets[fromAddr]; isOwn {
					continue
				}
				deposits = append(deposits, Transfer{
					Chain:          "solana",
					TxHash:         sig,
					LogIndex:       i * 10,
					From:           fromAddr,
					To:             pk,
					Token:          NativeToken,
					Amount:         new(big.Int).SetUint64(delta),
					BlockNumber:    tx.Slot,
					BlockHash:      blockHash,
					BlockTimestamp: blockTime,
				})
			} else if post < pre {
				outflows = append(outflows, SolanaOutflow{
					Signature: sig,
					From:      pk,
					To:        primarySOLReceiver,
					Token:     NativeToken,
					Amount:    new(big.Int).SetUint64(pre - post),
					Slot:      tx.Slot,
				})
			}
		}
	}

	sort.Slice(deposits, func(i, j int) bool {
		return deposits[i].LogIndex < deposits[j].LogIndex
	})
	return deposits, outflows
}
