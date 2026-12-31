package steering

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/forgia-labs/forgia/internal/vault"
)

// SourceAccess is granted by the CLI caller, independent of the manifest.
// Custom GitHub repositories use "github.com/owner/repository". Custom HTTPS
// sources use the exact HTTPS origin, for example "https://packages.example".
type SourceAccess struct {
	Network        bool
	AllowedOrigins []string
}

type downloadTarget struct {
	asset *url.URL
	hosts []string
}

func (d downloadTarget) allowed(u *url.URL) bool {
	if u.Scheme != "https" || u.User != nil || u.Opaque != "" || u.Fragment != "" ||
		(u.Port() != "" && u.Port() != "443") {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if !slices.Contains(d.hosts, host) {
		return false
	}
	if host == "github.com" {
		// GitHub's initial repository and asset path are pinned as well as the
		// hostname. A same-host redirect cannot select a different repository.
		return u.EscapedPath() == d.asset.EscapedPath() && u.RawQuery == "" && !u.ForceQuery
	}
	return true
}

func sourceTarget(access SourceAccess, source ProjectSource, tag, asset string) (downloadTarget, error) {
	blocked := func(message string) (downloadTarget, error) {
		return downloadTarget{}, vault.Errorf(vault.CodePolicyDenied, "steering_source_denied: %s", message)
	}
	if !access.Network {
		return blocked("network access must be enabled explicitly for this command")
	}
	if !source.valid() || !releaseTag.MatchString(tag) || !releaseTag.MatchString(asset) {
		return downloadTarget{}, vault.Errorf(vault.CodeInvalidInput, "invalid steering asset locator")
	}
	var target downloadTarget
	switch source.Kind {
	case "github-release":
		origin := "github.com/" + source.Repository
		if source.Repository != defaultRepository && !slices.Contains(access.AllowedOrigins, origin) {
			return blocked("the exact GitHub repository has not been authorized")
		}
		target.asset = &url.URL{
			Scheme: "https", Host: "github.com", Path: "/" + source.Repository + "/releases/download/" + tag + "/" + asset,
		}
		target.hosts = []string{"github.com", "release-assets.githubusercontent.com", "objects.githubusercontent.com"}
	case "https-directory":
		base, err := url.Parse(source.URL)
		if err != nil {
			return downloadTarget{}, vault.Errorf(vault.CodeInvalidInput, "invalid HTTPS steering source")
		}
		host := strings.ToLower(base.Hostname())
		origin := "https://" + host
		if !slices.Contains(access.AllowedOrigins, origin) {
			return blocked("the exact HTTPS origin has not been authorized")
		}
		target.asset = base.JoinPath(tag, asset)
		target.hosts = []string{host}
	default:
		return blocked("the source does not permit an HTTPS download")
	}
	if !target.allowed(target.asset) {
		return blocked("the locked asset is outside the permitted download scope")
	}
	return target, nil
}

var blockedPublicRanges = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("3fff::/20"),
}

var globalIPv6 = netip.MustParsePrefix("2000::/3")

func publicAssetAddress(address netip.Addr) bool {
	ip := address.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Zone() != "" || (ip.Is6() && !globalIPv6.Contains(ip)) {
		return false
	}
	for _, reserved := range blockedPublicRanges {
		if reserved.Contains(ip) {
			return false
		}
	}
	return true
}

func (d downloadTarget) dial(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil || port != "443" || !slices.Contains(d.hosts, strings.ToLower(host)) {
		return nil, errors.New("steering download endpoint is not allowed")
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil || len(ips) == 0 {
		return nil, errors.New("steering download host did not resolve")
	}
	for _, ip := range ips {
		if !publicAssetAddress(ip) {
			return nil, errors.New("steering download host resolved to a non-public address")
		}
	}
	dialer := net.Dialer{Timeout: 8 * time.Second}
	for _, ip := range ips {
		conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.Unmap().String(), port))
		if err == nil {
			return conn, nil
		}
		if ctx.Err() != nil {
			break
		}
	}
	return nil, errors.New("could not connect to permitted steering download addresses")
}

func (d downloadTarget) checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) > 3 || !d.allowed(req.URL) {
		return errors.New("steering download redirect is not allowed")
	}
	req.Header.Del("Referer")
	req.Header.Del("Authorization")
	req.Header.Del("Cookie")
	return nil
}

func downloadAsset(ctx context.Context, access SourceAccess, source ProjectSource, tag, asset string, limit int64) ([]byte, error) {
	target, err := sourceTarget(access, source, tag, asset)
	if err != nil {
		return nil, err
	}
	transport := &http.Transport{
		DialContext: target.dial, DisableCompression: true, TLSHandshakeTimeout: 8 * time.Second,
		ResponseHeaderTimeout: 10 * time.Second, MaxResponseHeaderBytes: 32 << 10,
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 30 * time.Second, CheckRedirect: target.checkRedirect}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.asset.String(), nil)
	if err != nil {
		return nil, vault.Errorf(vault.CodeInvalidInput, "invalid steering asset request")
	}
	res, err := client.Do(req)
	if err != nil {
		// A redirect may contain a temporary signed URL. Keep URLs out of error text.
		return nil, fail("steering_source_unavailable", ProjectManifestPath, "the permitted steering asset could not be fetched")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fail("steering_source_unavailable", ProjectManifestPath, "the package source returned HTTP %d", res.StatusCode)
	}
	if res.ContentLength > limit {
		return nil, fail("steering_archive_size", ProjectManifestPath, "the download exceeds the permitted size")
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return nil, fail("steering_source_unavailable", ProjectManifestPath, "the package source did not return a complete response")
	}
	if int64(len(raw)) > limit {
		return nil, fail("steering_archive_size", ProjectManifestPath, "the download exceeds the permitted size")
	}
	return raw, nil
}
