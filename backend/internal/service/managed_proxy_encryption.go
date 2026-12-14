package service

import (
	"context"
	"errors"
	"strings"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
)

const managedProxyCipherPrefix = "enc:managed:v1:"

type managedProxyDeletionContextKey struct{}

func withManagedProxyDeletion(ctx context.Context) context.Context {
	return context.WithValue(ctx, managedProxyDeletionContextKey{}, true)
}

type encryptedManagedProxyRepository struct {
	ProxyRepository
	encryptor SecretEncryptor
}

// WrapEncryptedManagedProxyRepository preserves historical ordinary proxies.
// Managed credentials are plaintext only inside service values, never in rows.
func WrapEncryptedManagedProxyRepository(inner ProxyRepository, encryptor SecretEncryptor) ProxyRepository {
	return &encryptedManagedProxyRepository{ProxyRepository: inner, encryptor: encryptor}
}

func (r *encryptedManagedProxyRepository) decode(p *Proxy) error {
	return DecodeManagedProxyCredential(p, r.encryptor)
}

// DecodeManagedProxyCredential is also used by account eager-loading; those
// reads intentionally bypass ProxyRepository and must never emit ciphertext.
func DecodeManagedProxyCredential(p *Proxy, encryptor SecretEncryptor) error {
	if p == nil || !strings.HasPrefix(p.Username, "mh_") || !strings.HasPrefix(p.Password, managedProxyCipherPrefix) {
		return nil
	}
	if encryptor == nil {
		return errors.New("managed proxy decryption is unavailable")
	}
	plain, err := encryptor.Decrypt(strings.TrimPrefix(p.Password, managedProxyCipherPrefix))
	if err != nil || plain == "" {
		return errors.New("managed proxy credential cannot be decrypted")
	}
	p.Password = plain
	return nil
}
func (r *encryptedManagedProxyRepository) encode(p *Proxy) (*Proxy, error) {
	copy := *p
	if !strings.HasPrefix(copy.Username, "mh_") || copy.Password == "" {
		return &copy, nil
	}
	if strings.HasPrefix(copy.Password, managedProxyCipherPrefix) {
		return nil, errors.New("managed proxy ciphertext is not an input credential")
	}
	if r.encryptor == nil {
		return nil, errors.New("managed proxy encryption is unavailable")
	}
	cipher, err := r.encryptor.Encrypt(copy.Password)
	if err != nil || cipher == "" {
		return nil, errors.New("managed proxy credential cannot be encrypted")
	}
	copy.Password = managedProxyCipherPrefix + cipher
	return &copy, nil
}
func (r *encryptedManagedProxyRepository) Create(ctx context.Context, p *Proxy) error {
	copy, err := r.encode(p)
	if err != nil {
		return err
	}
	if err = r.ProxyRepository.Create(ctx, copy); err != nil {
		return err
	}
	if err = r.decode(copy); err != nil {
		return err
	}
	*p = *copy
	return nil
}
func (r *encryptedManagedProxyRepository) Update(ctx context.Context, p *Proxy) error {
	copy, err := r.encode(p)
	if err != nil {
		return err
	}
	if err = r.ProxyRepository.Update(ctx, copy); err != nil {
		return err
	}
	if err = r.decode(copy); err != nil {
		return err
	}
	*p = *copy
	return nil
}
func (r *encryptedManagedProxyRepository) GetByID(ctx context.Context, id int64) (*Proxy, error) {
	p, err := r.ProxyRepository.GetByID(ctx, id)
	if err == nil {
		err = r.decode(p)
	}
	if err != nil {
		return nil, err
	}
	return p, nil
}

func (r *encryptedManagedProxyRepository) Delete(ctx context.Context, id int64) error {
	p, err := r.ProxyRepository.GetByID(ctx, id)
	if err != nil {
		return err
	}
	allowed, _ := ctx.Value(managedProxyDeletionContextKey{}).(bool)
	if p != nil && strings.HasPrefix(p.Username, "mh_") && strings.HasPrefix(p.Password, managedProxyCipherPrefix) && !allowed {
		return infraerrors.Conflict("MANAGED_PROXY_RELEASE_REQUIRED", "Remove this static proxy from its managed node page so its listener can be closed safely")
	}
	return r.ProxyRepository.Delete(ctx, id)
}
func (r *encryptedManagedProxyRepository) decodeList(p []Proxy, err error) ([]Proxy, error) {
	if err != nil {
		return nil, err
	}
	for i := range p {
		if err = r.decode(&p[i]); err != nil {
			return nil, err
		}
	}
	return p, nil
}
func (r *encryptedManagedProxyRepository) decodeCounts(p []ProxyWithAccountCount, err error) ([]ProxyWithAccountCount, error) {
	if err != nil {
		return nil, err
	}
	for i := range p {
		if err = r.decode(&p[i].Proxy); err != nil {
			return nil, err
		}
	}
	return p, nil
}
func (r *encryptedManagedProxyRepository) ListByIDs(ctx context.Context, ids []int64) ([]Proxy, error) {
	p, e := r.ProxyRepository.ListByIDs(ctx, ids)
	return r.decodeList(p, e)
}
func (r *encryptedManagedProxyRepository) ListActive(ctx context.Context) ([]Proxy, error) {
	p, e := r.ProxyRepository.ListActive(ctx)
	return r.decodeList(p, e)
}
func (r *encryptedManagedProxyRepository) ListAllForFallback(ctx context.Context) ([]Proxy, error) {
	p, e := r.ProxyRepository.ListAllForFallback(ctx)
	return r.decodeList(p, e)
}
func (r *encryptedManagedProxyRepository) ListActiveWithAccountCount(ctx context.Context) ([]ProxyWithAccountCount, error) {
	p, e := r.ProxyRepository.ListActiveWithAccountCount(ctx)
	return r.decodeCounts(p, e)
}
func (r *encryptedManagedProxyRepository) List(ctx context.Context, q pagination.PaginationParams) ([]Proxy, *pagination.PaginationResult, error) {
	p, page, e := r.ProxyRepository.List(ctx, q)
	p, e = r.decodeList(p, e)
	return p, page, e
}
func (r *encryptedManagedProxyRepository) ListWithFilters(ctx context.Context, q pagination.PaginationParams, protocol, status, search string) ([]Proxy, *pagination.PaginationResult, error) {
	p, page, e := r.ProxyRepository.ListWithFilters(ctx, q, protocol, status, search)
	p, e = r.decodeList(p, e)
	return p, page, e
}
func (r *encryptedManagedProxyRepository) ListWithFiltersAndAccountCount(ctx context.Context, q pagination.PaginationParams, protocol, status, search string) ([]ProxyWithAccountCount, *pagination.PaginationResult, error) {
	p, page, e := r.ProxyRepository.ListWithFiltersAndAccountCount(ctx, q, protocol, status, search)
	p, e = r.decodeCounts(p, e)
	return p, page, e
}
func (r *encryptedManagedProxyRepository) ExistsByHostPortAuth(ctx context.Context, host string, port int, user, password string) (bool, error) {
	if !strings.HasPrefix(user, "mh_") {
		return r.ProxyRepository.ExistsByHostPortAuth(ctx, host, port, user, password)
	}
	rows, err := r.ListAllForFallback(ctx)
	if err != nil {
		return false, err
	}
	for _, p := range rows {
		if p.SubsiteID != nil {
			continue
		}
		if p.Host == host && p.Port == port && p.Username == user && p.Password == password {
			return true, nil
		}
	}
	return false, nil
}

func (r *encryptedManagedProxyRepository) subsiteRepo() (SubsiteProxyRepository, error) {
	if r == nil || r.ProxyRepository == nil {
		return nil, ErrServiceUnavailable
	}
	sr, ok := r.ProxyRepository.(SubsiteProxyRepository)
	if !ok || sr == nil {
		return nil, ErrServiceUnavailable
	}
	return sr, nil
}

func rejectManagedPrefixOnSubsiteProxy(p *Proxy) error {
	if p == nil {
		return nil
	}
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(p.Username)), "mh_") {
		return infraerrors.BadRequest("INVALID_PROXY_USERNAME", "proxy username prefix is not allowed")
	}
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(p.Password)), "enc:") {
		return infraerrors.BadRequest("INVALID_PROXY_PASSWORD", "proxy password prefix is not allowed")
	}
	return nil
}

func (r *encryptedManagedProxyRepository) CreateForSubsite(ctx context.Context, subsiteID int64, proxy *Proxy) error {
	sr, err := r.subsiteRepo()
	if err != nil {
		return err
	}
	if err := rejectManagedPrefixOnSubsiteProxy(proxy); err != nil {
		return err
	}
	return sr.CreateForSubsite(ctx, subsiteID, proxy)
}

func (r *encryptedManagedProxyRepository) GetByIDForSubsite(ctx context.Context, subsiteID, id int64) (*Proxy, error) {
	sr, err := r.subsiteRepo()
	if err != nil {
		return nil, err
	}
	return sr.GetByIDForSubsite(ctx, subsiteID, id)
}

func (r *encryptedManagedProxyRepository) UpdateForSubsite(ctx context.Context, subsiteID int64, proxy *Proxy) error {
	sr, err := r.subsiteRepo()
	if err != nil {
		return err
	}
	if err := rejectManagedPrefixOnSubsiteProxy(proxy); err != nil {
		return err
	}
	return sr.UpdateForSubsite(ctx, subsiteID, proxy)
}

func (r *encryptedManagedProxyRepository) DeleteForSubsite(ctx context.Context, subsiteID, id int64) error {
	sr, err := r.subsiteRepo()
	if err != nil {
		return err
	}
	return sr.DeleteForSubsite(ctx, subsiteID, id)
}

func (r *encryptedManagedProxyRepository) ListBySubsiteWithFiltersAndAccountCount(
	ctx context.Context,
	subsiteID int64,
	params pagination.PaginationParams,
	protocol, status, search string,
) ([]ProxyWithAccountCount, *pagination.PaginationResult, error) {
	sr, err := r.subsiteRepo()
	if err != nil {
		return nil, nil, err
	}
	return sr.ListBySubsiteWithFiltersAndAccountCount(ctx, subsiteID, params, protocol, status, search)
}

func (r *encryptedManagedProxyRepository) ListActiveBySubsite(ctx context.Context, subsiteID int64) ([]Proxy, error) {
	sr, err := r.subsiteRepo()
	if err != nil {
		return nil, err
	}
	return sr.ListActiveBySubsite(ctx, subsiteID)
}

func (r *encryptedManagedProxyRepository) ListActiveBySubsiteWithAccountCount(ctx context.Context, subsiteID int64) ([]ProxyWithAccountCount, error) {
	sr, err := r.subsiteRepo()
	if err != nil {
		return nil, err
	}
	return sr.ListActiveBySubsiteWithAccountCount(ctx, subsiteID)
}

func (r *encryptedManagedProxyRepository) WithSubsiteProxyTx(ctx context.Context, subsiteID int64, fn func(txCtx context.Context) error) error {
	if r != nil && r.ProxyRepository != nil {
		if runner, ok := r.ProxyRepository.(SubsiteProxyTxRunner); ok && runner != nil {
			return runner.WithSubsiteProxyTx(ctx, subsiteID, fn)
		}
	}
	return fn(ctx)
}

func (r *encryptedManagedProxyRepository) CountBySubsite(ctx context.Context, subsiteID int64) (int64, error) {
	sr, err := r.subsiteRepo()
	if err != nil {
		return 0, err
	}
	return sr.CountBySubsite(ctx, subsiteID)
}

func (r *encryptedManagedProxyRepository) CountAccountsByProxyIDForSubsite(ctx context.Context, subsiteID, proxyID int64) (int64, error) {
	sr, err := r.subsiteRepo()
	if err != nil {
		return 0, err
	}
	return sr.CountAccountsByProxyIDForSubsite(ctx, subsiteID, proxyID)
}
