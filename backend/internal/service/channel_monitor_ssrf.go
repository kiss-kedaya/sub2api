package service

import (
	"context"
	"errors"
	"net"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
)

// SSRF 防护 helper：
//   - validateEndpoint 在 admin 提交时阻止 http/loopback/私网/云元数据 URL
//   - safeDialContext 委托 urlvalidator.NewSafeDialContext 在 socket 层再次校验真实 IP，防止 DNS rebinding
//
// 已知 cloud metadata hostname 拒绝列表（小写比较）。
var monitorBlockedHostnames = map[string]struct{}{
	"localhost":                  {},
	"localhost.localdomain":      {},
	"metadata":                   {},
	"metadata.google.internal":   {},
	"metadata.goog":              {},
	"instance-data":              {},
	"instance-data.ec2.internal": {},
}

var monitorSafeDialContext = urlvalidator.NewSafeDialContext(urlvalidator.OutboundPolicy{
	AllowPrivate:      false,
	AllowInsecureHTTP: true,
})

// isBlockedHostname 判断 hostname 是否命中黑名单。
func isBlockedHostname(hostname string) bool {
	hostname = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(hostname)), ".")
	if hostname == "" {
		return true
	}
	if _, blocked := monitorBlockedHostnames[hostname]; blocked {
		return true
	}
	return urlvalidator.IsBlockedHost(hostname)
}

// isPrivateIP 判断 IP 是否落在禁止段（委托 urlvalidator.IsPublicNetIP 全量封禁清单）。
func isPrivateIP(ip net.IP) bool {
	return !urlvalidator.IsPublicNetIP(ip)
}

// isPrivateOrLoopbackHost 解析 hostname 的所有 A/AAAA 记录，
// 任一 IP 落在私网/保留段即认为不安全（委托 urlvalidator.ValidateOutboundHost）。
func isPrivateOrLoopbackHost(ctx context.Context, hostname string) (bool, error) {
	if isBlockedHostname(hostname) {
		return true, nil
	}
	if ip := net.ParseIP(hostname); ip != nil {
		return !urlvalidator.IsPublicNetIP(ip), nil
	}
	err := urlvalidator.ValidateOutboundHost(ctx, hostname, false)
	if err == nil {
		return false, nil
	}
	if errors.Is(err, urlvalidator.ErrOutboundDNSLookupFailed) {
		return false, err
	}
	return true, nil
}

// outboundHostIsPublic 判断管理员填写的出站主机能否访问：已知元数据/回环主机名、
// 非公网字面量 IP、解析到任何非公网地址，以及解析失败/超时/空结果，一律不能。
func outboundHostIsPublic(ctx context.Context, host string) bool {
	return !isBlockedHostname(host) && urlvalidator.ValidateOutboundHost(ctx, host, false) == nil
}

// safeDialContext 在真实 dial 前再次校验目标 IP，防止 DNS rebinding。
func safeDialContext(ctx context.Context, network, address string) (net.Conn, error) {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return nil, urlvalidator.ErrOutboundTargetNotAllowed
	}
	if isBlockedHostname(host) {
		return nil, urlvalidator.ErrOutboundTargetNotAllowed
	}
	return monitorSafeDialContext(ctx, network, address)
}
