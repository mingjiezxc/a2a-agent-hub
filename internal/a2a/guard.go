package a2a

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ErrBlockedHost is returned when a target resolves to an address the hub
// refuses to contact. The wrapped detail names the offending address.
var ErrBlockedHost = errors.New("目标地址被拒绝：禁止访问内网、回环或云元数据地址")

// ErrInvalidTargetURL is returned for URLs that are not absolute http(s) URLs.
var ErrInvalidTargetURL = errors.New("Agent 地址必须是 http(s) 绝对地址")

// neverAllowed are cloud metadata endpoints that stay blocked even when
// private hosts are allowed: 169.254.169.254 (all major clouds), Aliyun's
// 100.100.100.200 and Oracle's 192.0.0.192, plus the AWS IPv6 metadata address.
var neverAllowed = []net.IP{
	net.ParseIP("169.254.169.254").To4(),
	net.ParseIP("169.254.170.2").To4(),
	net.ParseIP("100.100.100.200").To4(),
	net.ParseIP("192.0.0.192").To4(),
	net.ParseIP("fd00:ec2::254"),
}

var cgnat = &net.IPNet{IP: net.IPv4(100, 64, 0, 0), Mask: net.CIDRMask(10, 32)}

// Guard enforces SSRF protections for outbound A2A traffic. It resolves host
// names itself and dials the resolved IP, so a DNS answer cannot smuggle a
// private address past validation after the check.
type Guard struct {
	// AllowPrivate permits loopback, RFC1918 and IPv6 ULA targets. Link-local,
	// multicast, unspecified and cloud metadata addresses stay blocked.
	AllowPrivate bool
	// DialTimeout bounds a single TCP connection attempt.
	DialTimeout time.Duration
}

// NewGuard builds a Guard. allowPrivate comes from A2A_ALLOW_PRIVATE_HOSTS.
func NewGuard(allowPrivate bool) *Guard {
	return &Guard{AllowPrivate: allowPrivate, DialTimeout: 10 * time.Second}
}

// CheckIP returns nil when ip may be contacted.
func (g *Guard) CheckIP(ip net.IP) error {
	if ip == nil {
		return fmt.Errorf("%w: 空地址", ErrBlockedHost)
	}
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}
	for _, blocked := range neverAllowed {
		if blocked.Equal(ip) {
			return fmt.Errorf("%w: 元数据地址 %s", ErrBlockedHost, ip)
		}
	}
	if ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsInterfaceLocalMulticast() {
		return fmt.Errorf("%w: 链路本地地址 %s", ErrBlockedHost, ip)
	}
	if ip.IsUnspecified() {
		return fmt.Errorf("%w: 未指定地址 %s", ErrBlockedHost, ip)
	}
	if ip.IsMulticast() {
		return fmt.Errorf("%w: 组播地址 %s", ErrBlockedHost, ip)
	}
	if g.AllowPrivate {
		return nil
	}
	if ip.IsLoopback() {
		return fmt.Errorf("%w: 回环地址 %s", ErrBlockedHost, ip)
	}
	if ip.IsPrivate() {
		return fmt.Errorf("%w: 内网地址 %s", ErrBlockedHost, ip)
	}
	if v4 := ip.To4(); v4 != nil && cgnat.Contains(v4) {
		return fmt.Errorf("%w: 运营商级 NAT 地址 %s", ErrBlockedHost, ip)
	}
	return nil
}

// ValidateURL checks that raw is an absolute http(s) URL whose host resolves
// exclusively to permitted addresses. It performs DNS resolution.
func (g *Guard) ValidateURL(ctx context.Context, raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, fmt.Errorf("%w: 地址为空", ErrInvalidTargetURL)
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidTargetURL, err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("%w: 协议 %q 不受支持", ErrInvalidTargetURL, u.Scheme)
	}
	if u.Host == "" || u.Hostname() == "" {
		return nil, fmt.Errorf("%w: 缺少主机名", ErrInvalidTargetURL)
	}
	if u.User != nil {
		return nil, fmt.Errorf("%w: 地址中不允许携带凭据", ErrInvalidTargetURL)
	}
	if err := g.ValidateHost(ctx, u.Hostname()); err != nil {
		return nil, err
	}
	return u, nil
}

// ValidateHost resolves host and rejects it when any answer is not permitted.
func (g *Guard) ValidateHost(ctx context.Context, host string) error {
	host = strings.TrimSpace(host)
	if host == "" {
		return fmt.Errorf("%w: 缺少主机名", ErrInvalidTargetURL)
	}
	if ip := net.ParseIP(host); ip != nil {
		return g.CheckIP(ip)
	}
	if strings.EqualFold(host, "localhost") && !g.AllowPrivate {
		return fmt.Errorf("%w: 回环主机 localhost", ErrBlockedHost)
	}
	lookupCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	addrs, err := net.DefaultResolver.LookupIPAddr(lookupCtx, host)
	if err != nil {
		return fmt.Errorf("无法解析主机 %s: %w", host, err)
	}
	if len(addrs) == 0 {
		return fmt.Errorf("无法解析主机 %s: 无地址记录", host)
	}
	var blocked error
	for _, addr := range addrs {
		if err := g.CheckIP(addr.IP); err != nil {
			blocked = err
			break
		}
	}
	if blocked != nil {
		return fmt.Errorf("主机 %s: %w", host, blocked)
	}
	return nil
}

// DialContext implements the SSRF-safe dialer: the host is resolved here and
// every candidate IP is validated before a connection is attempted.
func (g *Guard) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("无法解析连接地址 %q: %w", addr, err)
	}
	timeout := g.DialTimeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	dialer := &net.Dialer{Timeout: timeout, KeepAlive: 30 * time.Second}

	if ip := net.ParseIP(host); ip != nil {
		if err := g.CheckIP(ip); err != nil {
			return nil, err
		}
		return dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
	}

	addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, fmt.Errorf("无法解析主机 %s: %w", host, err)
	}
	if len(addrs) == 0 {
		return nil, fmt.Errorf("无法解析主机 %s: 无地址记录", host)
	}
	var lastErr error
	attempts := 0
	for _, addr := range addrs {
		if err := g.CheckIP(addr.IP); err != nil {
			lastErr = err
			continue
		}
		attempts++
		conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(addr.IP.String(), port))
		if err == nil {
			return conn, nil
		}
		lastErr = err
	}
	if attempts == 0 && lastErr != nil {
		return nil, fmt.Errorf("主机 %s: %w", host, lastErr)
	}
	return nil, fmt.Errorf("连接 %s 失败: %w", host, lastErr)
}

// HTTPClient returns an http.Client that only talks to permitted addresses and
// validates every redirect hop.
func (g *Guard) HTTPClient(timeout time.Duration) *http.Client {
	transport := &http.Transport{
		// Never route agent traffic through an environment proxy: the proxy
		// would resolve the host itself and bypass the address checks.
		Proxy:                 nil,
		DialContext:           g.DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          32,
		MaxIdleConnsPerHost:   4,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: time.Second,
	}
	return &http.Client{
		Transport:     transport,
		Timeout:       timeout,
		CheckRedirect: g.checkRedirect,
	}
}

func (g *Guard) checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 5 {
		return fmt.Errorf("Agent 地址重定向次数过多")
	}
	if req.URL == nil {
		return fmt.Errorf("%w: 重定向地址为空", ErrBlockedHost)
	}
	if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
		return fmt.Errorf("%w: 重定向到不支持的协议 %q", ErrBlockedHost, req.URL.Scheme)
	}
	if len(via) > 0 {
		first := via[0].URL
		if first != nil && !strings.EqualFold(first.Host, req.URL.Host) {
			return fmt.Errorf("%w: 不允许跨主机重定向（%s -> %s）", ErrBlockedHost, first.Host, req.URL.Host)
		}
		if first != nil && first.Scheme == "https" && req.URL.Scheme != "https" {
			return fmt.Errorf("%w: 不允许 HTTPS 降级重定向", ErrBlockedHost)
		}
	}
	if ip := net.ParseIP(req.URL.Hostname()); ip != nil {
		return g.CheckIP(ip)
	}
	if strings.EqualFold(req.URL.Hostname(), "localhost") && !g.AllowPrivate {
		return fmt.Errorf("%w: 重定向到回环主机", ErrBlockedHost)
	}
	return nil
}
