package config

import (
	"flag"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

const systemProxyCacheTTL = 5 * time.Second

type systemProxyConfig struct {
	HTTPProxy  *url.URL
	HTTPSProxy *url.URL
	SOCKSProxy *url.URL
	Bypass     []string
}

var (
	sysProxyMu      sync.Mutex
	sysProxyCached  systemProxyConfig
	sysProxyAt      time.Time
	sysProxyNowFn   = time.Now
	sysProxyFetchFn = fetchOSSystemProxy
)

func isRunningUnderGoTest() bool {
	return flag.Lookup("test.v") != nil
}

func getCachedSystemProxy() systemProxyConfig {
	sysProxyMu.Lock()
	overridden := sysProxyFetchOverridden
	nowFn := sysProxyNowFn
	fetchFn := sysProxyFetchFn
	// Keep unit tests strictly isolated from the developer's real OS proxy settings
	// unless a test explicitly installs a stub via sysProxyFetchFn.
	if isRunningUnderGoTest() && !overridden {
		sysProxyMu.Unlock()
		return systemProxyConfig{}
	}
	now := nowFn()
	if !sysProxyAt.IsZero() && now.Sub(sysProxyAt) < systemProxyCacheTTL {
		cached := sysProxyCached
		sysProxyMu.Unlock()
		return cached
	}
	sysProxyMu.Unlock()

	fresh := fetchFn()

	sysProxyMu.Lock()
	sysProxyCached = fresh
	sysProxyAt = nowFn()
	sysProxyMu.Unlock()
	return fresh
}

var sysProxyFetchOverridden bool

func getEnvCaseInsensitive(upper string) string {
	if v := strings.TrimSpace(os.Getenv(upper)); v != "" {
		return v
	}
	return strings.TrimSpace(os.Getenv(strings.ToLower(upper)))
}

func envProxyForRequest(req *http.Request) (proxy *url.URL, bypassed bool) {
	if req == nil || req.URL == nil {
		return nil, false
	}
	noProxy := getEnvCaseInsensitive("NO_PROXY")
	if noProxy != "" {
		rules := strings.Split(noProxy, ",")
		if matchProxyBypass(req.URL.Hostname(), rules, true) {
			return nil, true
		}
	}
	scheme := strings.ToLower(strings.TrimSpace(req.URL.Scheme))
	var raw string
	if scheme == "https" {
		raw = getEnvCaseInsensitive("HTTPS_PROXY")
	}
	if raw == "" && scheme == "http" {
		raw = getEnvCaseInsensitive("HTTP_PROXY")
	}
	if raw == "" {
		raw = getEnvCaseInsensitive("ALL_PROXY")
	}
	if raw == "" {
		return nil, false
	}
	return buildProxyURL("http", raw, ""), false
}

// AutoProxyFunc resolves the outbound proxy when no explicit proxy_url is set:
// 1. Always bypasses loopback/local targets (localhost, 127.0.0.1, ::1, *.local).
// 2. Respects standard environment variables (HTTPS_PROXY, HTTP_PROXY, ALL_PROXY, NO_PROXY).
// 3. Falls back to the OS System Proxy (macOS SystemConfiguration / Windows Internet Settings).
// 4. Connects directly when neither environment nor OS proxy is configured.
func AutoProxyFunc(req *http.Request) (*url.URL, error) {
	if req == nil || req.URL == nil {
		return nil, nil
	}
	if isLoopbackOrLocalHost(req.URL.Hostname()) {
		return nil, nil
	}
	if envProxy, bypassed := envProxyForRequest(req); bypassed {
		return nil, nil
	} else if envProxy != nil {
		return envProxy, nil
	}
	sys := getCachedSystemProxy()
	return sys.proxyForRequest(req), nil
}

func (s systemProxyConfig) proxyForRequest(req *http.Request) *url.URL {
	if req == nil || req.URL == nil {
		return nil
	}
	host := strings.ToLower(strings.TrimSpace(req.URL.Hostname()))
	if host == "" || isLoopbackOrLocalHost(host) {
		return nil
	}
	if matchProxyBypass(host, s.Bypass, false) {
		return nil
	}
	scheme := strings.ToLower(strings.TrimSpace(req.URL.Scheme))
	switch scheme {
	case "https":
		if s.HTTPSProxy != nil {
			return s.HTTPSProxy
		}
		if s.HTTPProxy != nil {
			return s.HTTPProxy
		}
		return s.SOCKSProxy
	default:
		if s.HTTPProxy != nil {
			return s.HTTPProxy
		}
		if s.HTTPSProxy != nil {
			return s.HTTPSProxy
		}
		return s.SOCKSProxy
	}
}

func isLoopbackOrLocalHost(host string) bool {
	h := strings.Trim(strings.ToLower(strings.TrimSpace(host)), "[]")
	if h == "" {
		return false
	}
	if h == "localhost" || h == "127.0.0.1" || h == "::1" || h == "0.0.0.0" || strings.HasSuffix(h, ".local") {
		return true
	}
	if ip := net.ParseIP(h); ip != nil && ip.IsLoopback() {
		return true
	}
	return false
}

func matchProxyBypass(host string, rules []string, allowBareSuffix bool) bool {
	if len(rules) == 0 {
		return false
	}
	h := strings.Trim(strings.ToLower(strings.TrimSpace(host)), "[]")
	ip := net.ParseIP(h)
	for _, raw := range rules {
		rule := strings.ToLower(strings.TrimSpace(raw))
		if rule == "" {
			continue
		}
		if rule == "*" {
			return true
		}
		if rule == "<local>" {
			if ip == nil && !strings.Contains(h, ".") && !strings.Contains(h, ":") {
				return true
			}
			continue
		}
		if strings.Contains(rule, "/") && ip != nil {
			// Handle shorthand IPv4 CIDRs like macOS "169.254/16" without mangling IPv6 CIDRs like "fe80::/10".
			cidr := rule
			if parts := strings.SplitN(rule, "/", 2); len(parts) == 2 && !strings.Contains(parts[0], ":") {
				octets := strings.Split(parts[0], ".")
				for len(octets) < 4 {
					octets = append(octets, "0")
				}
				cidr = strings.Join(octets, ".") + "/" + parts[1]
			}
			if _, ipNet, err := net.ParseCIDR(cidr); err == nil && ipNet.Contains(ip) {
				return true
			}
			continue
		}
		// Strip optional :port on non-IPv6 host rules (e.g. "example.com:443").
		if !strings.HasPrefix(rule, "[") && strings.Count(rule, ":") == 1 {
			if ruleHost, _, err := net.SplitHostPort(rule); err == nil && ruleHost != "" {
				rule = ruleHost
			}
		}
		rule = strings.Trim(rule, "[]")
		if strings.HasPrefix(rule, "*.") {
			suffix := rule[1:] // ".example.com"
			if strings.HasSuffix(h, suffix) || h == rule[2:] {
				return true
			}
			continue
		}
		if strings.HasPrefix(rule, ".") {
			if strings.HasSuffix(h, rule) || h == rule[1:] {
				return true
			}
			continue
		}
		if h == rule {
			return true
		}
		if allowBareSuffix && ip == nil && net.ParseIP(rule) == nil && strings.HasSuffix(h, "."+rule) {
			return true
		}
	}
	return false
}

func buildProxyURL(scheme, host, port string) *url.URL {
	h := strings.TrimSpace(host)
	p := strings.TrimSpace(port)
	if h == "" {
		return nil
	}
	if strings.Contains(h, "://") {
		if u, err := url.Parse(h); err == nil && u.Host != "" {
			return u
		}
		return nil
	}
	hostPort := h
	if p != "" && p != "0" {
		hostPort = net.JoinHostPort(strings.Trim(h, "[]"), p)
	}
	u, err := url.Parse(scheme + "://" + hostPort)
	if err != nil || u.Host == "" {
		return nil
	}
	return u
}

// parseDarwinScutilProxy parses the textual output of `scutil --proxy`.
func parseDarwinScutilProxy(output string) systemProxyConfig {
	kv := make(map[string]string)
	var bypass []string
	inExceptions := false

	for _, rawLine := range strings.Split(output, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "ExceptionsList") && strings.Contains(line, "<array>") {
			inExceptions = true
			continue
		}
		if inExceptions {
			if line == "}" {
				inExceptions = false
				continue
			}
			if _, val, ok := strings.Cut(line, ":"); ok {
				if v := strings.TrimSpace(val); v != "" {
					bypass = append(bypass, v)
				}
			}
			continue
		}
		if k, v, ok := strings.Cut(line, ":"); ok {
			kv[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}

	var cfg systemProxyConfig
	cfg.Bypass = bypass
	if kv["HTTPEnable"] == "1" {
		cfg.HTTPProxy = buildProxyURL("http", kv["HTTPProxy"], kv["HTTPPort"])
	}
	if kv["HTTPSEnable"] == "1" {
		cfg.HTTPSProxy = buildProxyURL("http", kv["HTTPSProxy"], kv["HTTPSPort"])
	}
	if kv["SOCKSEnable"] == "1" {
		cfg.SOCKSProxy = buildProxyURL("socks5", kv["SOCKSProxy"], kv["SOCKSPort"])
	}
	return cfg
}

// parseWindowsProxyServer parses the Windows Internet Settings ProxyServer and ProxyOverride strings.
// ProxyServer may be either a single "host:port" or a semicolon-delimited map like
// "http=127.0.0.1:7890;https=127.0.0.1:7890;socks=127.0.0.1:7891".
func parseWindowsProxyServer(proxyServer, proxyOverride string) systemProxyConfig {
	var cfg systemProxyConfig
	for _, entry := range strings.Split(proxyOverride, ";") {
		if trimmed := strings.TrimSpace(entry); trimmed != "" {
			cfg.Bypass = append(cfg.Bypass, trimmed)
		}
	}

	raw := strings.TrimSpace(proxyServer)
	if raw == "" {
		return cfg
	}
	if !strings.Contains(raw, "=") {
		u := buildProxyURL("http", raw, "")
		cfg.HTTPProxy = u
		cfg.HTTPSProxy = u
		return cfg
	}

	for _, part := range strings.Split(raw, ";") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		val := strings.TrimSpace(v)
		if val == "" {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "http":
			cfg.HTTPProxy = buildProxyURL("http", val, "")
		case "https":
			cfg.HTTPSProxy = buildProxyURL("http", val, "")
		case "socks", "socks5":
			cfg.SOCKSProxy = buildProxyURL("socks5", val, "")
		}
	}
	return cfg
}
