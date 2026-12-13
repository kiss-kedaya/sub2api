package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/model"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

type tlsFingerprintProfileRepository struct {
	client *ent.Client
}

// NewTLSFingerprintProfileRepository 创建 TLS 指纹模板仓库
func NewTLSFingerprintProfileRepository(client *ent.Client) service.TLSFingerprintProfileRepository {
	return &tlsFingerprintProfileRepository{client: client}
}

const tlsFingerprintProfileColumns = `
	id, name, description, enable_grease,
	cipher_suites, curves, point_formats, signature_algorithms,
	alpn_protocols, supported_versions, key_share_groups, psk_modes,
	extensions, created_at, updated_at`

// List 获取所有模板
func (r *tlsFingerprintProfileRepository) List(ctx context.Context) ([]*model.TLSFingerprintProfile, error) {
	rows, err := clientFromContext(ctx, r.client).QueryContext(
		ctx,
		`SELECT `+tlsFingerprintProfileColumns+` FROM tls_fingerprint_profiles ORDER BY name ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	result := make([]*model.TLSFingerprintProfile, 0)
	for rows.Next() {
		p, err := scanTLSFingerprintProfile(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

// GetByID 根据 ID 获取模板
func (r *tlsFingerprintProfileRepository) GetByID(ctx context.Context, id int64) (*model.TLSFingerprintProfile, error) {
	rows, err := clientFromContext(ctx, r.client).QueryContext(
		ctx,
		`SELECT `+tlsFingerprintProfileColumns+` FROM tls_fingerprint_profiles WHERE id = $1`,
		id,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return nil, nil
	}
	p, err := scanTLSFingerprintProfile(rows)
	if err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return p, nil
}

// Create 创建模板
func (r *tlsFingerprintProfileRepository) Create(ctx context.Context, p *model.TLSFingerprintProfile) (*model.TLSFingerprintProfile, error) {
	args, err := tlsFingerprintProfileWriteArgs(p)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	args = append(args, now, now)

	const query = `
		INSERT INTO tls_fingerprint_profiles (
			name, description, enable_grease,
			cipher_suites, curves, point_formats, signature_algorithms,
			alpn_protocols, supported_versions, key_share_groups, psk_modes,
			extensions, created_at, updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
		RETURNING ` + tlsFingerprintProfileColumns

	rows, err := clientFromContext(ctx, r.client).QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return nil, sql.ErrNoRows
	}
	created, err := scanTLSFingerprintProfile(rows)
	if err != nil {
		return nil, err
	}
	return created, rows.Err()
}

// Update 更新模板
func (r *tlsFingerprintProfileRepository) Update(ctx context.Context, p *model.TLSFingerprintProfile) (*model.TLSFingerprintProfile, error) {
	writeArgs, err := tlsFingerprintProfileWriteArgs(p)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	args := make([]any, 0, len(writeArgs)+2)
	args = append(args, p.ID)
	args = append(args, writeArgs...)
	args = append(args, now)

	const query = `
		UPDATE tls_fingerprint_profiles
		SET name = $2,
		    description = $3,
		    enable_grease = $4,
		    cipher_suites = $5,
		    curves = $6,
		    point_formats = $7,
		    signature_algorithms = $8,
		    alpn_protocols = $9,
		    supported_versions = $10,
		    key_share_groups = $11,
		    psk_modes = $12,
		    extensions = $13,
		    updated_at = $14
		WHERE id = $1
		RETURNING ` + tlsFingerprintProfileColumns

	rows, err := clientFromContext(ctx, r.client).QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return nil, sql.ErrNoRows
	}
	updated, err := scanTLSFingerprintProfile(rows)
	if err != nil {
		return nil, err
	}
	return updated, rows.Err()
}

// Delete 删除模板
func (r *tlsFingerprintProfileRepository) Delete(ctx context.Context, id int64) error {
	res, err := clientFromContext(ctx, r.client).ExecContext(
		ctx,
		`DELETE FROM tls_fingerprint_profiles WHERE id = $1`,
		id,
	)
	if err != nil {
		return err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return errors.New("tls_fingerprint_profile not found")
	}
	return nil
}

func tlsFingerprintProfileWriteArgs(p *model.TLSFingerprintProfile) ([]any, error) {
	var desc any
	if p.Description != nil {
		desc = *p.Description
	}
	marshalUint16 := func(s []uint16) (any, error) {
		if len(s) == 0 {
			return nil, nil
		}
		b, err := json.Marshal(s)
		if err != nil {
			return nil, err
		}
		return string(b), nil
	}
	marshalStrings := func(s []string) (any, error) {
		if len(s) == 0 {
			return nil, nil
		}
		b, err := json.Marshal(s)
		if err != nil {
			return nil, err
		}
		return string(b), nil
	}

	cipherSuites, err := marshalUint16(p.CipherSuites)
	if err != nil {
		return nil, err
	}
	curves, err := marshalUint16(p.Curves)
	if err != nil {
		return nil, err
	}
	pointFormats, err := marshalUint16(p.PointFormats)
	if err != nil {
		return nil, err
	}
	sigAlgs, err := marshalUint16(p.SignatureAlgorithms)
	if err != nil {
		return nil, err
	}
	alpn, err := marshalStrings(p.ALPNProtocols)
	if err != nil {
		return nil, err
	}
	versions, err := marshalUint16(p.SupportedVersions)
	if err != nil {
		return nil, err
	}
	keyShare, err := marshalUint16(p.KeyShareGroups)
	if err != nil {
		return nil, err
	}
	pskModes, err := marshalUint16(p.PSKModes)
	if err != nil {
		return nil, err
	}
	extensions, err := marshalUint16(p.Extensions)
	if err != nil {
		return nil, err
	}

	return []any{
		p.Name,
		desc,
		p.EnableGREASE,
		cipherSuites,
		curves,
		pointFormats,
		sigAlgs,
		alpn,
		versions,
		keyShare,
		pskModes,
		extensions,
	}, nil
}

func scanTLSFingerprintProfile(rows *sql.Rows) (*model.TLSFingerprintProfile, error) {
	var (
		p                                                                          model.TLSFingerprintProfile
		desc                                                                       sql.NullString
		cipherRaw, curvesRaw, pointRaw, sigRaw, alpnRaw, verRaw, ksRaw, pskRaw, ex []byte
	)
	if err := rows.Scan(
		&p.ID,
		&p.Name,
		&desc,
		&p.EnableGREASE,
		&cipherRaw,
		&curvesRaw,
		&pointRaw,
		&sigRaw,
		&alpnRaw,
		&verRaw,
		&ksRaw,
		&pskRaw,
		&ex,
		&p.CreatedAt,
		&p.UpdatedAt,
	); err != nil {
		return nil, err
	}
	if desc.Valid {
		v := desc.String
		p.Description = &v
	}

	unmarshalU16 := func(raw []byte) ([]uint16, error) {
		out := []uint16{}
		if len(raw) == 0 || string(raw) == "null" {
			return out, nil
		}
		if err := json.Unmarshal(raw, &out); err != nil {
			return nil, err
		}
		if out == nil {
			out = []uint16{}
		}
		return out, nil
	}
	unmarshalStr := func(raw []byte) ([]string, error) {
		out := []string{}
		if len(raw) == 0 || string(raw) == "null" {
			return out, nil
		}
		if err := json.Unmarshal(raw, &out); err != nil {
			return nil, err
		}
		if out == nil {
			out = []string{}
		}
		return out, nil
	}

	var err error
	if p.CipherSuites, err = unmarshalU16(cipherRaw); err != nil {
		return nil, err
	}
	if p.Curves, err = unmarshalU16(curvesRaw); err != nil {
		return nil, err
	}
	if p.PointFormats, err = unmarshalU16(pointRaw); err != nil {
		return nil, err
	}
	if p.SignatureAlgorithms, err = unmarshalU16(sigRaw); err != nil {
		return nil, err
	}
	if p.ALPNProtocols, err = unmarshalStr(alpnRaw); err != nil {
		return nil, err
	}
	if p.SupportedVersions, err = unmarshalU16(verRaw); err != nil {
		return nil, err
	}
	if p.KeyShareGroups, err = unmarshalU16(ksRaw); err != nil {
		return nil, err
	}
	if p.PSKModes, err = unmarshalU16(pskRaw); err != nil {
		return nil, err
	}
	if p.Extensions, err = unmarshalU16(ex); err != nil {
		return nil, err
	}
	return &p, nil
}
