package proxypool

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

var nonProxyOutboundTypes = map[string]bool{
	"direct":   true,
	"block":    true,
	"dns":      true,
	"selector": true,
	"urltest":  true,
}

// ParseSubscriptionContent parses sing-box JSON, Clash/Mihomo YAML, or
// Base64/plain share URI lists into sing-box-ready ProxyNode records.
func ParseSubscriptionContent(raw, subID, subName string) ([]ProxyNode, int, error) {
	trimmed := strings.TrimSpace(strings.TrimPrefix(raw, "\xef\xbb\xbf"))
	if trimmed == "" {
		return nil, 0, errors.New("订阅内容为空")
	}

	// 1. sing-box JSON config or outbound array
	if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
		if nodes, skipped, ok := parseSingBoxJSON(trimmed, subID, subName); ok {
			if len(nodes) == 0 {
				return nil, skipped, errors.New("未在 sing-box 配置中找到可用代理节点")
			}
			return assignStableNodeIDs(nodes, subID), skipped, nil
		}
	}

	// 2. Clash / Mihomo YAML subscription
	if looksLikeClashYAML(trimmed) {
		nodes, skipped, err := parseClashYAML(trimmed, subID, subName)
		if err == nil && len(nodes) > 0 {
			return assignStableNodeIDs(nodes, subID), skipped, nil
		}
	}

	// 3. Plain URI lines or Base64-encoded URI lines
	uriText := trimmed
	if !containsProxyScheme(trimmed) {
		if decoded, ok := decodeBase64Flexible(trimmed); ok && containsProxyScheme(decoded) {
			uriText = decoded
		}
	}
	if !containsProxyScheme(uriText) {
		// Try Clash YAML as fallback even without obvious header.
		if nodes, skipped, err := parseClashYAML(trimmed, subID, subName); err == nil && len(nodes) > 0 {
			return assignStableNodeIDs(nodes, subID), skipped, nil
		}
		return nil, 0, errors.New("未能识别订阅格式，支持 Base64/节点链接、Clash YAML 或 sing-box JSON")
	}

	nodes, skipped := parseShareURIs(uriText, subID, subName)
	if len(nodes) == 0 {
		return nil, skipped, errors.New("未解析到有效代理节点，请检查订阅链接或节点格式")
	}
	return assignStableNodeIDs(nodes, subID), skipped, nil
}

// The display name and endpoint may be shared by distinct routes. Compare
// the normalized outbound as well, including after a JSON save and reload.
func nodeIdentity(n ProxyNode) string {
	return n.Name + "\x00" + outboundFingerprint(n.Outbound)
}

func assignStableNodeIDs(nodes []ProxyNode, subID string) []ProxyNode {
	seen := make(map[string]int, len(nodes))
	for i := range nodes {
		if nodes[i].Outbound != nil {
			nodes[i].Outbound["tag"] = "proxy"
		}
		key := nodeIdentity(nodes[i])
		sum := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%s\x00%d", subID, key, seen[key])))
		nodes[i].ID = "node_" + hex.EncodeToString(sum[:16])
		seen[key]++
	}
	return nodes
}

func containsProxyScheme(text string) bool {
	lower := strings.ToLower(text)
	for _, scheme := range []string{"vless://", "vmess://", "trojan://", "ss://", "hysteria2://", "hy2://", "tuic://", "socks://", "socks5://", "http://", "https://"} {
		if strings.Contains(lower, scheme) {
			return true
		}
	}
	return false
}

func looksLikeClashYAML(text string) bool {
	for _, line := range strings.Split(text, "\n") {
		t := strings.TrimSpace(line)
		if t == "proxies:" || strings.HasPrefix(t, "proxies:") {
			return true
		}
	}
	return false
}

func decodeBase64Flexible(raw string) (string, bool) {
	cleaned := strings.NewReplacer("\r", "", "\n", "", " ", "", "\t", "").Replace(strings.TrimSpace(raw))
	if cleaned == "" {
		return "", false
	}
	// Try standard and URL-safe, with and without padding.
	encodings := []*base64.Encoding{
		base64.RawStdEncoding,
		base64.StdEncoding,
		base64.RawURLEncoding,
		base64.URLEncoding,
	}
	noPad := strings.TrimRight(cleaned, "=")
	for _, enc := range encodings {
		input := cleaned
		if enc == base64.RawStdEncoding || enc == base64.RawURLEncoding {
			input = noPad
		}
		if b, err := enc.DecodeString(input); err == nil && len(b) > 0 {
			return string(b), true
		}
	}
	return "", false
}

func parseSingBoxJSON(raw, subID, subName string) ([]ProxyNode, int, bool) {
	var rawOutbounds []map[string]any
	if strings.HasPrefix(raw, "[") {
		if err := json.Unmarshal([]byte(raw), &rawOutbounds); err != nil {
			return nil, 0, false
		}
	} else {
		var doc struct {
			Outbounds []map[string]any `json:"outbounds"`
		}
		if err := json.Unmarshal([]byte(raw), &doc); err != nil || len(doc.Outbounds) == 0 {
			return nil, 0, false
		}
		rawOutbounds = doc.Outbounds
	}

	nodes := make([]ProxyNode, 0, len(rawOutbounds))
	skipped := 0
	for _, ob := range rawOutbounds {
		typ := strings.ToLower(strings.TrimSpace(asString(ob["type"])))
		if typ == "" || nonProxyOutboundTypes[typ] {
			continue
		}
		server := strings.TrimSpace(asString(ob["server"]))
		port := asInt(ob["server_port"])
		if server == "" && typ != "wireguard" {
			skipped++
			continue
		}
		name := strings.TrimSpace(asString(ob["tag"]))
		if name == "" {
			name = fmt.Sprintf("%s:%d", server, port)
		}
		cloned := cloneMap(ob)
		cloned["tag"] = "proxy"
		nodes = append(nodes, ProxyNode{
			SubscriptionID:   subID,
			SubscriptionName: subName,
			Name:             name,
			Type:             typ,
			Server:           server,
			Port:             port,
			Outbound:         cloned,
		})
	}
	return nodes, skipped, true
}

func parseShareURIs(text, subID, subName string) ([]ProxyNode, int) {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	nodes := make([]ProxyNode, 0, len(lines))
	skipped := 0
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "//") {
			continue
		}
		node, err := parseSingleShareURI(line, subID, subName)
		if err != nil {
			skipped++
			continue
		}
		nodes = append(nodes, node)
	}
	return nodes, skipped
}

func parseSingleShareURI(raw, subID, subName string) (ProxyNode, error) {
	idx := strings.Index(raw, "://")
	if idx <= 0 {
		return ProxyNode{}, errors.New("not a URI")
	}
	scheme := strings.ToLower(raw[:idx])
	switch scheme {
	case "vless":
		return parseVLESSURI(raw, subID, subName)
	case "vmess":
		return parseVMessURI(raw, subID, subName)
	case "trojan":
		return parseTrojanURI(raw, subID, subName)
	case "ss":
		return parseSSURI(raw, subID, subName)
	case "hysteria2", "hy2":
		return parseHysteria2URI(raw, subID, subName)
	case "tuic":
		return parseTUICURI(raw, subID, subName)
	case "socks", "socks5", "socks5h":
		return parseSocksOrHTTPURI(raw, "socks", subID, subName)
	case "http", "https":
		return parseSocksOrHTTPURI(raw, "http", subID, subName)
	default:
		return ProxyNode{}, fmt.Errorf("unsupported scheme %s", scheme)
	}
}

func parseVLESSURI(raw, subID, subName string) (ProxyNode, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return ProxyNode{}, err
	}
	host := u.Hostname()
	port, err := strconv.Atoi(u.Port())
	if host == "" || err != nil || port <= 0 {
		return ProxyNode{}, errors.New("invalid vless host/port")
	}
	uuid := u.User.Username()
	if uuid == "" {
		return ProxyNode{}, errors.New("missing vless uuid")
	}
	q := u.Query()
	name := decodeFragment(u.Fragment, fmt.Sprintf("%s:%d", host, port))

	ob := map[string]any{
		"type":        "vless",
		"tag":         "proxy",
		"server":      host,
		"server_port": port,
		"uuid":        uuid,
	}
	if flow := strings.TrimSpace(q.Get("flow")); flow != "" {
		ob["flow"] = flow
	}
	if pe := strings.TrimSpace(q.Get("packetEncoding")); pe != "" {
		ob["packet_encoding"] = pe
	}

	security := strings.ToLower(strings.TrimSpace(q.Get("security")))
	if security == "tls" || security == "reality" {
		tlsObj := map[string]any{
			"enabled": true,
		}
		if sni := firstNonEmptyStr(q.Get("sni"), q.Get("peer"), host); sni != "" {
			tlsObj["server_name"] = sni
		}
		if isTruthy(q.Get("allowInsecure")) || isTruthy(q.Get("insecure")) {
			tlsObj["insecure"] = true
		}
		if alpn := splitCSV(q.Get("alpn")); len(alpn) > 0 {
			tlsObj["alpn"] = alpn
		}
		if fp := strings.TrimSpace(q.Get("fp")); fp != "" {
			tlsObj["utls"] = map[string]any{
				"enabled":     true,
				"fingerprint": fp,
			}
		}
		if security == "reality" {
			reality := map[string]any{
				"enabled":    true,
				"public_key": strings.TrimSpace(q.Get("pbk")),
			}
			if sid := strings.TrimSpace(q.Get("sid")); sid != "" {
				reality["short_id"] = sid
			}
			tlsObj["reality"] = reality
			if _, hasUTLS := tlsObj["utls"]; !hasUTLS {
				tlsObj["utls"] = map[string]any{"enabled": true, "fingerprint": "chrome"}
			}
		}
		ob["tls"] = tlsObj
	}

	if transport := buildTransportFromQuery(q.Get("type"), q.Get("path"), q.Get("host"), q.Get("serviceName")); transport != nil {
		ob["transport"] = transport
	}

	return ProxyNode{
		SubscriptionID:   subID,
		SubscriptionName: subName,
		Name:             name,
		Type:             "vless",
		Server:           host,
		Port:             port,
		Outbound:         ob,
	}, nil
}

func parseVMessURI(raw, subID, subName string) (ProxyNode, error) {
	payload := strings.TrimPrefix(raw, "vmess://")
	payload = strings.TrimPrefix(payload, "VMESS://")
	decoded, ok := decodeBase64Flexible(payload)
	if !ok {
		return ProxyNode{}, errors.New("invalid vmess base64")
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(decoded), &m); err != nil {
		return ProxyNode{}, err
	}
	host := strings.TrimSpace(asString(m["add"]))
	port := asInt(m["port"])
	uuid := strings.TrimSpace(asString(m["id"]))
	if host == "" || port <= 0 || uuid == "" {
		return ProxyNode{}, errors.New("invalid vmess fields")
	}
	name := firstNonEmptyStr(asString(m["ps"]), fmt.Sprintf("%s:%d", host, port))
	security := firstNonEmptyStr(asString(m["scy"]), "auto")
	ob := map[string]any{
		"type":        "vmess",
		"tag":         "proxy",
		"server":      host,
		"server_port": port,
		"uuid":        uuid,
		"security":    security,
		"alter_id":    asInt(m["aid"]),
	}
	if strings.EqualFold(asString(m["tls"]), "tls") {
		tlsObj := map[string]any{
			"enabled":     true,
			"server_name": firstNonEmptyStr(asString(m["sni"]), asString(m["host"]), host),
		}
		if alpn := splitCSV(asString(m["alpn"])); len(alpn) > 0 {
			tlsObj["alpn"] = alpn
		}
		if fp := strings.TrimSpace(asString(m["fp"])); fp != "" {
			tlsObj["utls"] = map[string]any{"enabled": true, "fingerprint": fp}
		}
		ob["tls"] = tlsObj
	}
	if transport := buildTransportFromQuery(asString(m["net"]), asString(m["path"]), asString(m["host"]), asString(m["path"])); transport != nil {
		ob["transport"] = transport
	}
	return ProxyNode{
		SubscriptionID:   subID,
		SubscriptionName: subName,
		Name:             name,
		Type:             "vmess",
		Server:           host,
		Port:             port,
		Outbound:         ob,
	}, nil
}

func parseTrojanURI(raw, subID, subName string) (ProxyNode, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return ProxyNode{}, err
	}
	host := u.Hostname()
	port, err := strconv.Atoi(u.Port())
	if host == "" || err != nil || port <= 0 {
		return ProxyNode{}, errors.New("invalid trojan host/port")
	}
	password := u.User.Username()
	if password == "" {
		return ProxyNode{}, errors.New("missing trojan password")
	}
	q := u.Query()
	name := decodeFragment(u.Fragment, fmt.Sprintf("%s:%d", host, port))
	tlsObj := map[string]any{
		"enabled":     true,
		"server_name": firstNonEmptyStr(q.Get("sni"), q.Get("peer"), host),
	}
	if isTruthy(q.Get("allowInsecure")) || isTruthy(q.Get("insecure")) {
		tlsObj["insecure"] = true
	}
	if alpn := splitCSV(q.Get("alpn")); len(alpn) > 0 {
		tlsObj["alpn"] = alpn
	}
	if fp := strings.TrimSpace(q.Get("fp")); fp != "" {
		tlsObj["utls"] = map[string]any{"enabled": true, "fingerprint": fp}
	}
	ob := map[string]any{
		"type":        "trojan",
		"tag":         "proxy",
		"server":      host,
		"server_port": port,
		"password":    password,
		"tls":         tlsObj,
	}
	if transport := buildTransportFromQuery(q.Get("type"), q.Get("path"), q.Get("host"), q.Get("serviceName")); transport != nil {
		ob["transport"] = transport
	}
	return ProxyNode{
		SubscriptionID:   subID,
		SubscriptionName: subName,
		Name:             name,
		Type:             "trojan",
		Server:           host,
		Port:             port,
		Outbound:         ob,
	}, nil
}

func parseSSURI(raw, subID, subName string) (ProxyNode, error) {
	rest := raw[len("ss://"):]
	fragment := ""
	if hashIdx := strings.Index(rest, "#"); hashIdx >= 0 {
		fragment = rest[hashIdx+1:]
		rest = rest[:hashIdx]
	}
	queryPart := ""
	if qIdx := strings.Index(rest, "?"); qIdx >= 0 {
		queryPart = rest[qIdx+1:]
		rest = rest[:qIdx]
	}

	var method, password, host string
	var port int

	if strings.Contains(rest, "@") {
		// SIP002: base64(method:password)@host:port or plain method:password@host:port
		atIdx := strings.LastIndex(rest, "@")
		userInfo := rest[:atIdx]
		hostPort := rest[atIdx+1:]
		if decoded, ok := decodeBase64Flexible(userInfo); ok && strings.Contains(decoded, ":") {
			userInfo = decoded
		} else if unesc, err := url.PathUnescape(userInfo); err == nil {
			userInfo = unesc
		}
		colonIdx := strings.Index(userInfo, ":")
		if colonIdx <= 0 {
			return ProxyNode{}, errors.New("invalid ss userinfo")
		}
		method = userInfo[:colonIdx]
		password = userInfo[colonIdx+1:]
		var err error
		host, port, err = splitHostPort(hostPort)
		if err != nil {
			return ProxyNode{}, err
		}
	} else {
		// Legacy: ss://base64(method:password@host:port)
		decoded, ok := decodeBase64Flexible(rest)
		if !ok {
			return ProxyNode{}, errors.New("invalid legacy ss base64")
		}
		atIdx := strings.LastIndex(decoded, "@")
		if atIdx <= 0 {
			return ProxyNode{}, errors.New("invalid legacy ss format")
		}
		userInfo := decoded[:atIdx]
		hostPort := decoded[atIdx+1:]
		colonIdx := strings.Index(userInfo, ":")
		if colonIdx <= 0 {
			return ProxyNode{}, errors.New("invalid legacy ss userinfo")
		}
		method = userInfo[:colonIdx]
		password = userInfo[colonIdx+1:]
		var err error
		host, port, err = splitHostPort(hostPort)
		if err != nil {
			return ProxyNode{}, err
		}
	}

	name := decodeFragment(fragment, fmt.Sprintf("%s:%d", host, port))
	ob := map[string]any{
		"type":        "shadowsocks",
		"tag":         "proxy",
		"server":      host,
		"server_port": port,
		"method":      method,
		"password":    password,
	}
	if queryPart != "" {
		if q, err := url.ParseQuery(queryPart); err == nil {
			if pluginRaw := strings.TrimSpace(q.Get("plugin")); pluginRaw != "" {
				parts := strings.SplitN(pluginRaw, ";", 2)
				pluginName := strings.TrimSpace(parts[0])
				if pluginName == "simple-obfs" {
					pluginName = "obfs-local"
				}
				if pluginName != "" {
					ob["plugin"] = pluginName
					if len(parts) == 2 && strings.TrimSpace(parts[1]) != "" {
						ob["plugin_opts"] = strings.TrimSpace(parts[1])
					}
				}
			}
		}
	}
	return ProxyNode{
		SubscriptionID:   subID,
		SubscriptionName: subName,
		Name:             name,
		Type:             "shadowsocks",
		Server:           host,
		Port:             port,
		Outbound:         ob,
	}, nil
}

func parseHysteria2URI(raw, subID, subName string) (ProxyNode, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return ProxyNode{}, err
	}
	host := u.Hostname()
	port, err := strconv.Atoi(u.Port())
	if host == "" || err != nil || port <= 0 {
		return ProxyNode{}, errors.New("invalid hysteria2 host/port")
	}
	password := u.User.Username()
	if p, ok := u.User.Password(); ok && p != "" {
		password = password + ":" + p
	}
	q := u.Query()
	name := decodeFragment(u.Fragment, fmt.Sprintf("%s:%d", host, port))

	tlsObj := map[string]any{
		"enabled":     true,
		"server_name": firstNonEmptyStr(q.Get("sni"), host),
	}
	if isTruthy(q.Get("insecure")) || isTruthy(q.Get("allowInsecure")) {
		tlsObj["insecure"] = true
	}
	ob := map[string]any{
		"type":        "hysteria2",
		"tag":         "proxy",
		"server":      host,
		"server_port": port,
		"password":    password,
		"tls":         tlsObj,
	}
	if obfsType := strings.TrimSpace(q.Get("obfs")); obfsType != "" && !strings.EqualFold(obfsType, "none") {
		ob["obfs"] = map[string]any{
			"type":     obfsType,
			"password": strings.TrimSpace(q.Get("obfs-password")),
		}
	}
	return ProxyNode{
		SubscriptionID:   subID,
		SubscriptionName: subName,
		Name:             name,
		Type:             "hysteria2",
		Server:           host,
		Port:             port,
		Outbound:         ob,
	}, nil
}

func parseTUICURI(raw, subID, subName string) (ProxyNode, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return ProxyNode{}, err
	}
	host := u.Hostname()
	port, err := strconv.Atoi(u.Port())
	if host == "" || err != nil || port <= 0 {
		return ProxyNode{}, errors.New("invalid tuic host/port")
	}
	uuid := u.User.Username()
	password, _ := u.User.Password()
	if uuid == "" {
		return ProxyNode{}, errors.New("missing tuic uuid")
	}
	q := u.Query()
	name := decodeFragment(u.Fragment, fmt.Sprintf("%s:%d", host, port))
	tlsObj := map[string]any{
		"enabled":     true,
		"server_name": firstNonEmptyStr(q.Get("sni"), host),
	}
	if isTruthy(q.Get("allow_insecure")) || isTruthy(q.Get("insecure")) {
		tlsObj["insecure"] = true
	}
	if alpn := splitCSV(q.Get("alpn")); len(alpn) > 0 {
		tlsObj["alpn"] = alpn
	}
	ob := map[string]any{
		"type":               "tuic",
		"tag":                "proxy",
		"server":             host,
		"server_port":        port,
		"uuid":               uuid,
		"password":           password,
		"congestion_control": firstNonEmptyStr(q.Get("congestion_control"), "bbr"),
		"tls":                tlsObj,
	}
	if mode := strings.TrimSpace(q.Get("udp_relay_mode")); mode != "" {
		ob["udp_relay_mode"] = mode
	}
	return ProxyNode{
		SubscriptionID:   subID,
		SubscriptionName: subName,
		Name:             name,
		Type:             "tuic",
		Server:           host,
		Port:             port,
		Outbound:         ob,
	}, nil
}

func parseSocksOrHTTPURI(raw, outType, subID, subName string) (ProxyNode, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return ProxyNode{}, err
	}
	host := u.Hostname()
	portStr := u.Port()
	if portStr == "" {
		switch strings.ToLower(u.Scheme) {
		case "https":
			portStr = "443"
		case "http":
			portStr = "80"
		default:
			portStr = "1080"
		}
	}
	port, err := strconv.Atoi(portStr)
	if host == "" || err != nil || port <= 0 {
		return ProxyNode{}, errors.New("invalid proxy host/port")
	}
	name := decodeFragment(u.Fragment, fmt.Sprintf("%s:%d", host, port))
	ob := map[string]any{
		"type":        outType,
		"tag":         "proxy",
		"server":      host,
		"server_port": port,
	}
	if u.User != nil {
		user := u.User.Username()
		pass, _ := u.User.Password()
		if user != "" {
			ob["username"] = user
		}
		if pass != "" {
			ob["password"] = pass
		}
	}
	if strings.EqualFold(u.Scheme, "https") {
		ob["tls"] = map[string]any{"enabled": true, "server_name": host}
	}
	return ProxyNode{
		SubscriptionID:   subID,
		SubscriptionName: subName,
		Name:             name,
		Type:             outType,
		Server:           host,
		Port:             port,
		Outbound:         ob,
	}, nil
}

func parseClashYAML(raw, subID, subName string) ([]ProxyNode, int, error) {
	var doc struct {
		Proxies []map[string]any `yaml:"proxies"`
	}
	if err := yaml.Unmarshal([]byte(raw), &doc); err != nil {
		return nil, 0, err
	}
	if len(doc.Proxies) == 0 {
		return nil, 0, errors.New("no proxies in yaml")
	}
	nodes := make([]ProxyNode, 0, len(doc.Proxies))
	skipped := 0
	for _, p := range doc.Proxies {
		node, err := clashProxyToNode(p, subID, subName)
		if err != nil {
			skipped++
			continue
		}
		nodes = append(nodes, node)
	}
	return nodes, skipped, nil
}

func clashProxyToNode(p map[string]any, subID, subName string) (ProxyNode, error) {
	typ := strings.ToLower(strings.TrimSpace(asString(p["type"])))
	server := strings.TrimSpace(asString(p["server"]))
	port := asInt(p["port"])
	if server == "" || port <= 0 {
		return ProxyNode{}, errors.New("invalid clash proxy server/port")
	}
	name := firstNonEmptyStr(asString(p["name"]), fmt.Sprintf("%s:%d", server, port))

	var sbType string
	ob := map[string]any{
		"tag":         "proxy",
		"server":      server,
		"server_port": port,
	}

	switch typ {
	case "ss":
		sbType = "shadowsocks"
		ob["type"] = sbType
		ob["method"] = asString(p["cipher"])
		ob["password"] = asString(p["password"])
		if ob["method"] == "" {
			return ProxyNode{}, errors.New("missing ss cipher")
		}
	case "vmess":
		sbType = "vmess"
		ob["type"] = sbType
		ob["uuid"] = asString(p["uuid"])
		ob["security"] = firstNonEmptyStr(asString(p["cipher"]), "auto")
		ob["alter_id"] = asInt(p["alterId"])
		if ob["uuid"] == "" {
			return ProxyNode{}, errors.New("missing vmess uuid")
		}
		if asBool(p["tls"]) {
			ob["tls"] = buildClashTLS(p, server, false)
		}
		if transport := buildClashTransport(p); transport != nil {
			ob["transport"] = transport
		}
	case "vless":
		sbType = "vless"
		ob["type"] = sbType
		ob["uuid"] = asString(p["uuid"])
		if ob["uuid"] == "" {
			return ProxyNode{}, errors.New("missing vless uuid")
		}
		if flow := strings.TrimSpace(asString(p["flow"])); flow != "" {
			ob["flow"] = flow
		}
		if asBool(p["tls"]) || p["reality-opts"] != nil {
			ob["tls"] = buildClashTLS(p, server, true)
		}
		if transport := buildClashTransport(p); transport != nil {
			ob["transport"] = transport
		}
	case "trojan":
		sbType = "trojan"
		ob["type"] = sbType
		ob["password"] = asString(p["password"])
		if ob["password"] == "" {
			return ProxyNode{}, errors.New("missing trojan password")
		}
		ob["tls"] = buildClashTLS(p, server, false)
		if transport := buildClashTransport(p); transport != nil {
			ob["transport"] = transport
		}
	case "hysteria2":
		sbType = "hysteria2"
		ob["type"] = sbType
		ob["password"] = asString(p["password"])
		ob["tls"] = buildClashTLS(p, server, false)
		if obfs := strings.TrimSpace(asString(p["obfs"])); obfs != "" {
			ob["obfs"] = map[string]any{
				"type":     obfs,
				"password": asString(p["obfs-password"]),
			}
		}
	case "tuic":
		sbType = "tuic"
		ob["type"] = sbType
		ob["uuid"] = asString(p["uuid"])
		ob["password"] = asString(p["password"])
		ob["congestion_control"] = firstNonEmptyStr(asString(p["congestion-controller"]), "bbr")
		ob["tls"] = buildClashTLS(p, server, false)
	case "socks5":
		sbType = "socks"
		ob["type"] = sbType
		if u := asString(p["username"]); u != "" {
			ob["username"] = u
		}
		if pw := asString(p["password"]); pw != "" {
			ob["password"] = pw
		}
	case "http":
		sbType = "http"
		ob["type"] = sbType
		if u := asString(p["username"]); u != "" {
			ob["username"] = u
		}
		if pw := asString(p["password"]); pw != "" {
			ob["password"] = pw
		}
		if asBool(p["tls"]) {
			ob["tls"] = buildClashTLS(p, server, false)
		}
	default:
		return ProxyNode{}, fmt.Errorf("unsupported clash proxy type %s", typ)
	}

	return ProxyNode{
		SubscriptionID:   subID,
		SubscriptionName: subName,
		Name:             name,
		Type:             sbType,
		Server:           server,
		Port:             port,
		Outbound:         ob,
	}, nil
}

func buildClashTLS(p map[string]any, defaultServer string, allowReality bool) map[string]any {
	tlsObj := map[string]any{
		"enabled":     true,
		"server_name": firstNonEmptyStr(asString(p["servername"]), asString(p["sni"]), defaultServer),
	}
	if asBool(p["skip-cert-verify"]) {
		tlsObj["insecure"] = true
	}
	if alpn := asStringSlice(p["alpn"]); len(alpn) > 0 {
		tlsObj["alpn"] = alpn
	}
	if fp := strings.TrimSpace(asString(p["client-fingerprint"])); fp != "" {
		tlsObj["utls"] = map[string]any{
			"enabled":     true,
			"fingerprint": fp,
		}
	}
	if allowReality {
		if ro := asMap(p["reality-opts"]); ro != nil {
			reality := map[string]any{
				"enabled":    true,
				"public_key": strings.TrimSpace(asString(ro["public-key"])),
			}
			if sid := strings.TrimSpace(asString(ro["short-id"])); sid != "" {
				reality["short_id"] = sid
			}
			tlsObj["reality"] = reality
			if _, hasUTLS := tlsObj["utls"]; !hasUTLS {
				tlsObj["utls"] = map[string]any{"enabled": true, "fingerprint": "chrome"}
			}
		}
	}
	return tlsObj
}

func buildClashTransport(p map[string]any) map[string]any {
	netType := strings.ToLower(strings.TrimSpace(asString(p["network"])))
	switch netType {
	case "ws":
		wsOpts := asMap(p["ws-opts"])
		t := map[string]any{"type": "ws"}
		if wsOpts != nil {
			if path := strings.TrimSpace(asString(wsOpts["path"])); path != "" {
				t["path"] = path
			}
			if hdrs := asMap(wsOpts["headers"]); len(hdrs) > 0 {
				hMap := make(map[string]string, len(hdrs))
				for k, v := range hdrs {
					if s := asString(v); s != "" {
						hMap[k] = s
					}
				}
				if len(hMap) > 0 {
					t["headers"] = hMap
				}
			}
		}
		return t
	case "grpc":
		grpcOpts := asMap(p["grpc-opts"])
		t := map[string]any{"type": "grpc"}
		if grpcOpts != nil {
			if sn := strings.TrimSpace(asString(grpcOpts["grpc-service-name"])); sn != "" {
				t["service_name"] = sn
			}
		}
		return t
	case "h2", "http":
		h2Opts := asMap(p["h2-opts"])
		t := map[string]any{"type": "http"}
		if h2Opts != nil {
			if path := strings.TrimSpace(asString(h2Opts["path"])); path != "" {
				t["path"] = path
			}
			if hosts := asStringSlice(h2Opts["host"]); len(hosts) > 0 {
				t["host"] = hosts
			}
		}
		return t
	default:
		return nil
	}
}

func buildTransportFromQuery(netType, path, host, serviceName string) map[string]any {
	switch strings.ToLower(strings.TrimSpace(netType)) {
	case "ws":
		t := map[string]any{"type": "ws"}
		if p := strings.TrimSpace(path); p != "" {
			t["path"] = p
		}
		if h := strings.TrimSpace(host); h != "" {
			t["headers"] = map[string]string{"Host": h}
		}
		return t
	case "grpc":
		t := map[string]any{"type": "grpc"}
		if sn := firstNonEmptyStr(serviceName, path); sn != "" {
			t["service_name"] = sn
		}
		return t
	case "http", "h2":
		t := map[string]any{"type": "http"}
		if p := strings.TrimSpace(path); p != "" {
			t["path"] = p
		}
		if hosts := splitCSV(host); len(hosts) > 0 {
			t["host"] = hosts
		}
		return t
	case "httpupgrade":
		t := map[string]any{"type": "httpupgrade"}
		if p := strings.TrimSpace(path); p != "" {
			t["path"] = p
		}
		if h := strings.TrimSpace(host); h != "" {
			t["host"] = h
		}
		return t
	default:
		return nil
	}
}

func splitHostPort(hostPort string) (string, int, error) {
	u, err := url.Parse("http://" + hostPort)
	if err != nil {
		return "", 0, err
	}
	port, err := strconv.Atoi(u.Port())
	if u.Hostname() == "" || err != nil || port <= 0 {
		return "", 0, errors.New("invalid host:port")
	}
	return u.Hostname(), port, nil
}

func decodeFragment(fragment, fallback string) string {
	if strings.TrimSpace(fragment) == "" {
		return fallback
	}
	if unesc, err := url.QueryUnescape(fragment); err == nil && strings.TrimSpace(unesc) != "" {
		return strings.TrimSpace(unesc)
	}
	if unesc, err := url.PathUnescape(fragment); err == nil && strings.TrimSpace(unesc) != "" {
		return strings.TrimSpace(unesc)
	}
	return strings.TrimSpace(fragment)
}

func splitCSV(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if t := strings.TrimSpace(p); t != "" {
			out = append(out, t)
		}
	}
	return out
}

func isTruthy(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes":
		return true
	default:
		return false
	}
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func asString(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case int:
		return strconv.Itoa(x)
	case int64:
		return strconv.FormatInt(x, 10)
	case float64:
		return strconv.FormatInt(int64(x), 10)
	case bool:
		return strconv.FormatBool(x)
	default:
		return ""
	}
}

func asInt(v any) int {
	switch x := v.(type) {
	case int:
		return x
	case int64:
		return int(x)
	case float64:
		return int(x)
	case string:
		n, _ := strconv.Atoi(strings.TrimSpace(x))
		return n
	default:
		return 0
	}
}

func asBool(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case string:
		return isTruthy(x)
	case int:
		return x != 0
	default:
		return false
	}
}

func asStringSlice(v any) []string {
	switch x := v.(type) {
	case []string:
		return x
	case []any:
		out := make([]string, 0, len(x))
		for _, item := range x {
			if s := strings.TrimSpace(asString(item)); s != "" {
				out = append(out, s)
			}
		}
		return out
	case string:
		return splitCSV(x)
	default:
		return nil
	}
}

func asMap(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	return nil
}

func cloneMap(src map[string]any) map[string]any {
	raw, err := json.Marshal(src)
	if err != nil {
		out := make(map[string]any, len(src))
		for k, v := range src {
			out[k] = v
		}
		return out
	}
	var dst map[string]any
	if err := json.Unmarshal(raw, &dst); err != nil {
		return src
	}
	return dst
}
