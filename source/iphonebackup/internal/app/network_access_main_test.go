package app

import "net/netip"

// httptest.NewRequest 的默认来源是 192.0.2.1；其余测试按局域网客户端访问。
func init() {
	extraLocalNetworkPrefixes = []netip.Prefix{netip.MustParsePrefix("192.0.2.1/32")}
}
