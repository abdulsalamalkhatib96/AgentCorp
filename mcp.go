package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"
)

const mcpVersion = "2025-11-25"

var aliasPattern = regexp.MustCompile("^[a-z][a-z0-9_-]{0,39}$")
var toolPattern = regexp.MustCompile("^[A-Za-z0-9_.-]{1,128}$")
var deniedNetworks = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("169.254.0.0/16"), netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"), netip.MustParsePrefix("192.88.99.0/24"),
	netip.MustParsePrefix("192.168.0.0/16"), netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"), netip.MustParsePrefix("224.0.0.0/3"),
}

func publicIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.Is4() || !ip.IsGlobalUnicast() {
		return false
	}
	for _, p := range deniedNetworks {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}
func validMCPEndpoint(s string) bool {
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" || (u.Port() != "" && u.Port() != "443") {
		return false
	}
	host := u.Hostname()
	if !strings.Contains(host, ".") || strings.HasSuffix(host, ".") || strings.ContainsAny(host, "% \t\r\n") {
		return false
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return false
	}
	return true
}
func configuredMCP() map[string]string {
	out := map[string]string{}
	var in map[string]string
	if json.Unmarshal([]byte(os.Getenv("AGENTCORP_MCP_ENDPOINTS")), &in) != nil {
		return out
	}
	for k, v := range in {
		if aliasPattern.MatchString(k) && validMCPEndpoint(v) {
			out[k] = v
		}
	}
	return out
}
func secureMCPClient() *http.Client {
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	tr := &http.Transport{Proxy: nil, DisableKeepAlives: true, TLSHandshakeTimeout: 5 * time.Second, ResponseHeaderTimeout: 12 * time.Second,
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(address)
			if err != nil || port != "443" {
				return nil, errors.New("MCP destination blocked")
			}
			ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip4", host)
			if err != nil || len(ips) == 0 {
				return nil, errors.New("MCP DNS resolution failed")
			}
			for _, ip := range ips {
				if !publicIP(ip) {
					return nil, errors.New("MCP non-public destination blocked")
				}
			}
			// Dial a checked IP, not the hostname; TLS still verifies the URL hostname.
			for _, ip := range ips {
				c, err := dialer.DialContext(ctx, "tcp4", net.JoinHostPort(ip.String(), port))
				if err == nil {
					return c, nil
				}
			}
			return nil, errors.New("MCP connection failed")
		}}
	return &http.Client{Transport: tr, Timeout: 25 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

type mcpClient struct {
	endpoint, token, version, session string
	http                              *http.Client
	next                              int
}
type rpcEnvelope struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   json.RawMessage `json:"error"`
	Method  string          `json:"method"`
}

func decodeRPC(data []byte, id int) (json.RawMessage, bool, error) {
	var e rpcEnvelope
	if json.Unmarshal(data, &e) != nil || e.JSONRPC != "2.0" {
		return nil, false, errors.New("Invalid MCP response")
	}
	if e.Method != "" {
		if len(e.ID) > 0 {
			return nil, false, errors.New("MCP server requests are unsupported")
		}
		return nil, false, nil
	}
	var got int
	if json.Unmarshal(e.ID, &got) != nil || got != id {
		return nil, false, errors.New("MCP response ID mismatch")
	}
	if len(e.Error) > 0 && string(e.Error) != "null" {
		return nil, true, errors.New("MCP RPC error")
	}
	if len(e.Result) == 0 || string(e.Result) == "null" {
		return nil, true, errors.New("MCP result missing")
	}
	return e.Result, true, nil
}
func readRPC(r io.Reader, contentType string, id int) (json.RawMessage, error) {
	media, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return nil, errors.New("Invalid MCP content type")
	}
	const limit = 256 << 10
	if media == "application/json" {
		b, err := io.ReadAll(io.LimitReader(r, limit+1))
		if err != nil || len(b) > limit {
			return nil, errors.New("MCP response exceeds limit")
		}
		result, matched, err := decodeRPC(b, id)
		if err != nil {
			return nil, err
		}
		if !matched {
			return nil, errors.New("MCP result missing")
		}
		return result, nil
	}
	if media != "text/event-stream" {
		return nil, errors.New("Unsupported MCP response type")
	}
	sc := bufio.NewScanner(io.LimitReader(r, limit+1))
	sc.Buffer(make([]byte, 4096), limit)
	var data []string
	total := 0
	for sc.Scan() {
		line := sc.Text()
		total += len(line) + 1
		if total > limit {
			return nil, errors.New("MCP stream exceeds limit")
		}
		if line == "" {
			if len(data) > 0 {
				result, matched, err := decodeRPC([]byte(strings.Join(data, "\n")), id)
				if err != nil {
					return nil, err
				}
				if matched {
					return result, nil
				}
				data = nil
			}
		} else if strings.HasPrefix(line, "data:") {
			data = append(data, strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
		}
	}
	return nil, errors.New("MCP stream ended without result")
}
func (c *mcpClient) rpc(ctx context.Context, method string, params any, notification bool) (json.RawMessage, error) {
	payload := map[string]any{"jsonrpc": "2.0", "method": method}
	if params != nil {
		payload["params"] = params
	}
	c.next++
	id := c.next
	if !notification {
		payload["id"] = id
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", c.endpoint, bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if c.version != "" {
		req.Header.Set("MCP-Protocol-Version", c.version)
	}
	if c.session != "" {
		req.Header.Set("Mcp-Session-Id", c.session)
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	res, err := c.http.Do(req)
	if err != nil {
		return nil, errors.New("MCP request failed")
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return nil, fmt.Errorf("MCP HTTP status %d", res.StatusCode)
	}
	if method == "initialize" {
		session := res.Header.Get("Mcp-Session-Id")
		if len(session) > 256 {
			return nil, errors.New("Invalid MCP session")
		}
		for _, ch := range session {
			if ch < 33 || ch > 126 {
				return nil, errors.New("Invalid MCP session")
			}
		}
		c.session = session
	}
	if notification {
		if res.StatusCode != 202 && res.StatusCode != 204 {
			return nil, errors.New("Unexpected MCP notification response")
		}
		return nil, nil
	}
	return readRPC(res.Body, res.Header.Get("Content-Type"), id)
}
func (c *mcpClient) initialize(ctx context.Context) error {
	result, err := c.rpc(ctx, "initialize", map[string]any{"protocolVersion": mcpVersion, "capabilities": map[string]any{}, "clientInfo": map[string]string{"name": "AgentCorp", "version": "0.4.0"}}, false)
	if err != nil {
		return err
	}
	var init struct {
		ProtocolVersion string                     `json:"protocolVersion"`
		Capabilities    map[string]json.RawMessage `json:"capabilities"`
	}
	if json.Unmarshal(result, &init) != nil {
		return errors.New("Invalid MCP initialization")
	}
	switch init.ProtocolVersion {
	case "2025-03-26", "2025-06-18", mcpVersion:
	default:
		return errors.New("Unsupported MCP protocol version")
	}
	if _, ok := init.Capabilities["tools"]; !ok {
		return errors.New("MCP tools capability missing")
	}
	c.version = init.ProtocolVersion
	_, err = c.rpc(ctx, "notifications/initialized", nil, true)
	return err
}

type discoveredTool struct {
	Name        string          `json:"name"`
	InputSchema json.RawMessage `json:"inputSchema"`
}

func (c *mcpClient) list(ctx context.Context) ([]discoveredTool, error) {
	var out []discoveredTool
	seen := map[string]bool{}
	cursor := ""
	for page := 0; page < 3; page++ {
		params := map[string]string{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		result, err := c.rpc(ctx, "tools/list", params, false)
		if err != nil {
			return nil, err
		}
		var response struct {
			Tools      []discoveredTool `json:"tools"`
			NextCursor string           `json:"nextCursor"`
		}
		if json.Unmarshal(result, &response) != nil || len(response.Tools)+len(out) > 100 {
			return nil, errors.New("MCP catalog limit exceeded")
		}
		for _, t := range response.Tools {
			if !toolPattern.MatchString(t.Name) || seen[t.Name] {
				return nil, errors.New("Invalid MCP tool name")
			}
			seen[t.Name] = true
			out = append(out, t)
		}
		if response.NextCursor == "" {
			return out, nil
		}
		if len(response.NextCursor) > 1024 || response.NextCursor == cursor {
			return nil, errors.New("Invalid MCP cursor")
		}
		cursor = response.NextCursor
	}
	return nil, errors.New("MCP catalog pagination limit exceeded")
}
func (c *mcpClient) call(ctx context.Context, name string, args json.RawMessage) (json.RawMessage, error) {
	return c.rpc(ctx, "tools/call", map[string]any{"name": name, "arguments": args}, false)
}
