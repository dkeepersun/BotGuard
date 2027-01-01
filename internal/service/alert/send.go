// Package alert decides when an operational problem is worth a message and
// delivers it to chat robots and webhooks (docs/deploy.md 告警通知). It holds
// no storage and no probes; internal/logic wires those in.
package alert

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Channel kinds.
const (
	KindDingTalk = "dingtalk"
	KindFeishu   = "feishu"
	KindWeCom    = "wecom"
	KindWebhook  = "webhook"
)

// Kinds lists the channel kinds in display order.
var Kinds = []string{KindDingTalk, KindFeishu, KindWeCom, KindWebhook}

// robots are the hosts and path each chat robot's address must have, so a
// robot kind can never post anywhere else.
var robots = map[string]struct {
	hosts []string
	path  string
}{
	KindDingTalk: {[]string{"oapi.dingtalk.com"}, "/robot/send"},
	KindFeishu:   {[]string{"open.feishu.cn", "open.larksuite.com"}, "/open-apis/bot/v2/hook/"},
	KindWeCom:    {[]string{"qyapi.weixin.qq.com"}, "/cgi-bin/webhook/send"},
}

const (
	maxURL    = 1000
	maxSecret = 200
	// maxText keeps a message inside WeCom's 2048-byte limit, the smallest.
	maxText = 1900
)

// Target is where a channel sends. Both fields are credentials: whoever has
// a robot's address can post to its group.
type Target struct {
	URL    string `json:"url"`
	Secret string `json:"secret,omitempty"`
}

// ErrBlockedAddress reports a webhook destination rejected by SSRF policy.
var ErrBlockedAddress = errors.New("目标地址不允许访问")

type blockedAddrError struct {
	msg string
}

func (e *blockedAddrError) Error() string { return e.msg }
func (e *blockedAddrError) Unwrap() error { return ErrBlockedAddress }

var (
	errBlockedAlways  = &blockedAddrError{msg: "不允许使用链路本地（云元数据）、广播或未指定地址"}
	errBlockedPrivate = &blockedAddrError{msg: "默认不允许将 Webhook 发送到本机或内网地址"}

	prefixZeroV4     = netip.MustParsePrefix("0.0.0.0/8")
	prefixCGNAT      = netip.MustParsePrefix("100.64.0.0/10")
	prefixBenchmark  = netip.MustParsePrefix("198.18.0.0/15")
	prefixReservedV4 = netip.MustParsePrefix("240.0.0.0/4")
	prefixNAT64      = netip.MustParsePrefix("64:ff9b::/96")
	prefixNAT64Local = netip.MustParsePrefix("64:ff9b:1::/48")
	prefix6to4       = netip.MustParsePrefix("2002::/16")
	prefixV4Compat   = netip.MustParsePrefix("::/96")
)

// Check validates a target with private webhook addresses disallowed; the
// error text is shown to the admin.
func (t Target) Check(kind string) error {
	return t.CheckWith(kind, false)
}

// CheckWith validates a target; allowPrivate permits loopback and private
// networks for KindWebhook while keeping link-local / metadata blocked.
func (t Target) CheckWith(kind string, allowPrivate bool) error {
	if len(t.URL) > maxURL || len(t.Secret) > maxSecret {
		return errors.New("地址或密钥过长")
	}
	u, err := url.Parse(t.URL)
	if err != nil || u.Host == "" || u.Opaque != "" {
		return errors.New("地址格式不正确，应为完整的 https:// 地址")
	}
	if u.User != nil || u.Fragment != "" {
		return errors.New("地址里不能带用户名、密码或 #")
	}
	if kind == KindWebhook {
		if u.Scheme != "https" && u.Scheme != "http" {
			return errors.New("地址必须以 https:// 或 http:// 开头")
		}
		return checkWebhookHost(u, allowPrivate)
	}
	r, ok := robots[kind]
	if !ok {
		return errors.New("不支持的渠道类型")
	}
	match := false
	for _, h := range r.hosts {
		match = match || u.Host == h
	}
	if u.Scheme != "https" || !match || !strings.HasPrefix(u.Path, r.path) {
		return fmt.Errorf("地址应以 https://%s%s 开头，请从群机器人的设置里完整复制", r.hosts[0], r.path)
	}
	if (kind == KindDingTalk && u.Query().Get("access_token") == "") || (kind == KindWeCom && u.Query().Get("key") == "") ||
		(kind == KindFeishu && len(u.Path) == len(r.path)) {
		return errors.New("地址不完整，请从群机器人的设置里完整复制")
	}
	if kind == KindWeCom && t.Secret != "" {
		return errors.New("企业微信机器人没有签名密钥，请留空")
	}
	return nil
}

func checkWebhookHost(u *url.URL, allowPrivate bool) error {
	if strings.Contains(u.Host, "%") {
		return errors.New("地址格式不正确，应为完整的 https:// 地址")
	}
	if strings.HasPrefix(u.Host, "[") {
		if !strings.HasSuffix(u.Host, "]") {
			if _, _, err := net.SplitHostPort(u.Host); err != nil {
				return errors.New("地址格式不正确，应为完整的 https:// 地址")
			}
		}
	} else if strings.Contains(u.Host, ":") {
		if _, _, err := net.SplitHostPort(u.Host); err != nil {
			return errors.New("地址格式不正确，应为完整的 https:// 地址")
		}
	}
	if port := u.Port(); port != "" {
		p, err := strconv.Atoi(port)
		if err != nil || p < 1 || p > 65535 {
			return errors.New("地址格式不正确，端口无效")
		}
	}
	host := u.Hostname()
	clean := strings.ToLower(strings.TrimSuffix(host, "."))
	if clean == "" {
		return errors.New("地址格式不正确，应为完整的 https:// 地址")
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		return checkAddr(ip, allowPrivate)
	}
	if strings.HasPrefix(u.Host, "[") || strings.Contains(host, ":") {
		return errors.New("地址格式不正确，应为完整的 https:// 地址")
	}
	if isNonCanonicalIPv4(clean) {
		return errors.New("地址格式不正确，IP 地址请使用标准十进制格式")
	}
	if !allowPrivate && isLocalhostName(clean) {
		return errBlockedPrivate
	}
	return nil
}

func isLocalhostName(clean string) bool {
	return clean == "localhost" || strings.HasSuffix(clean, ".localhost")
}

// isNonCanonicalIPv4 reports hostnames that are empty-labelled, end in an
// all-numeric TLD (impossible in DNS per RFC 3696, used by octal/short/dword
// IPv4 forms like 0177.0.0.1, 127.1, 2130706433), or consist solely of
// decimal/hex numeric labels (like 0x7f000001 or 0x7f.1).
func isNonCanonicalIPv4(clean string) bool {
	labels := strings.Split(clean, ".")
	allNumOrHex := true
	for _, l := range labels {
		if l == "" {
			return true
		}
		if !isAllDigits(l) && !isHexLabel(l) {
			allNumOrHex = false
		}
	}
	return allNumOrHex || isAllDigits(labels[len(labels)-1])
}

func isAllDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return len(s) > 0
}

func isHexLabel(s string) bool {
	if len(s) < 3 || s[0] != '0' || (s[1] != 'x' && s[1] != 'X') {
		return false
	}
	for i := 2; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

func checkAddr(addr netip.Addr, allowPrivate bool) error {
	if !addr.IsValid() || addr.Zone() != "" {
		return errBlockedAlways
	}
	addr = addr.Unmap()
	if addr.Is6() {
		switch {
		case prefixNAT64.Contains(addr):
			b := addr.As16()
			return checkAddr(netip.AddrFrom4([4]byte(b[12:16])), allowPrivate)
		case prefixNAT64Local.Contains(addr):
			b := addr.As16()
			if err := checkAddr(netip.AddrFrom4([4]byte{b[6], b[7], b[9], b[10]}), allowPrivate); err != nil {
				return err
			}
			if !allowPrivate {
				return errBlockedPrivate
			}
		case prefix6to4.Contains(addr):
			b := addr.As16()
			if err := checkAddr(netip.AddrFrom4([4]byte(b[2:6])), allowPrivate); err != nil {
				return err
			}
		case prefixV4Compat.Contains(addr) && !addr.IsUnspecified() && !addr.IsLoopback():
			b := addr.As16()
			return checkAddr(netip.AddrFrom4([4]byte(b[12:16])), allowPrivate)
		}
	}
	if addr.IsUnspecified() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() || addr.IsMulticast() {
		return errBlockedAlways
	}
	if addr.Is4() && (prefixZeroV4.Contains(addr) || prefixReservedV4.Contains(addr)) {
		return errBlockedAlways
	}
	if !allowPrivate {
		if addr.IsLoopback() || addr.IsPrivate() || prefixCGNAT.Contains(addr) || prefixBenchmark.Contains(addr) || !addr.IsGlobalUnicast() {
			return errBlockedPrivate
		}
	}
	return nil
}

// Hint identifies a target on a page without giving it away.
func (t Target) Hint() string {
	u, err := url.Parse(t.URL)
	if err != nil {
		return ""
	}
	return u.Host
}

// Notice statuses.
const (
	Firing   = "firing"
	Reminder = "reminder"
	Resolved = "resolved"
)

// Notice is one line of a message.
type Notice struct {
	Status string `json:"status"`
	Rule   string `json:"rule"`
	Key    string `json:"key"`
	Title  string `json:"title"`
	Detail string `json:"detail"`
	// Unix seconds; EndedAt only when resolved.
	StartedAt int64 `json:"started_at"`
	EndedAt   int64 `json:"ended_at,omitempty"`
}

var cst = time.FixedZone("CST", 8*3600)

// Text renders notices as one plain message. It starts with "BotGuard", so a
// robot restricted to a keyword can use that word.
func Text(site string, notices []Notice) string {
	firing := 0
	for _, n := range notices {
		if n.Status != Resolved {
			firing++
		}
	}
	head := "BotGuard 告警"
	if firing == 0 {
		head = "BotGuard 恢复"
	}
	if len(notices) > 1 {
		head += fmt.Sprintf("（%d 条）", len(notices))
	}
	if site != "" {
		head += "\n部署：" + clip(site, 200)
	}
	var b strings.Builder
	b.WriteString(head)
	for i, n := range notices {
		at := time.Unix(n.StartedAt, 0).In(cst).Format("01-02 15:04")
		var s string
		switch n.Status {
		case Resolved:
			s = fmt.Sprintf("\n\n[恢复] %s\n%s 开始，持续约 %s", clip(n.Title, 200), at, duration(n.EndedAt-n.StartedAt))
		case Reminder:
			s = fmt.Sprintf("\n\n[仍未恢复] %s\n%s\n%s 开始", clip(n.Title, 200), clip(n.Detail, 600), at)
		default:
			s = fmt.Sprintf("\n\n[异常] %s\n%s\n%s 开始", clip(n.Title, 200), clip(n.Detail, 600), at)
		}
		rest := fmt.Sprintf("\n\n另有 %d 条，见管理后台「告警通知」", len(notices)-i)
		if b.Len()+len(s)+len(rest) > maxText {
			b.WriteString(rest)
			break
		}
		b.WriteString(s)
	}
	return b.String()
}

func duration(sec int64) string {
	m := max(1, (sec+30)/60)
	if m < 60 {
		return fmt.Sprintf("%d 分钟", m)
	}
	if m%60 == 0 {
		return fmt.Sprintf("%d 小时", m/60)
	}
	return fmt.Sprintf("%d 小时 %d 分钟", m/60, m%60)
}

// clip cuts s to at most n bytes on a character boundary.
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	n -= len("…")
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…"
}

// Resolver looks up IP addresses for a hostname; nil uses net.DefaultResolver.
type Resolver interface {
	LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error)
}

type allowPrivateKey struct{}

// Sender posts messages. Errors never contain the target's address.
type Sender struct {
	Client *http.Client
	Now    func() time.Time
	// Site names the deployment in every message.
	Site string
	// AllowPrivate lets webhook channels target loopback and private
	// networks; link-local / cloud metadata addresses stay blocked.
	AllowPrivate bool
	// Resolver looks up target hosts; nil uses net.DefaultResolver.
	Resolver Resolver
}

// NewSender returns a sender that blocks private/loopback webhook addresses,
// gives up after timeout and follows no redirect.
func NewSender(site string, timeout time.Duration) *Sender {
	return NewSenderWithOptions(site, timeout, false)
}

// NewSenderWithOptions returns a sender configured with allowPrivate for
// KindWebhook channels and a DNS-rebinding-proof transport.
func NewSenderWithOptions(site string, timeout time.Duration, allowPrivate bool) *Sender {
	s := &Sender{Site: site, Now: time.Now, AllowPrivate: allowPrivate}
	s.Client = &http.Client{
		Timeout:       timeout,
		Transport:     s.newTransport(),
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return s
}

// SetAllowPrivate toggles whether KindWebhook channels may target loopback and
// private networks, dropping any idle connections when changed.
func (s *Sender) SetAllowPrivate(allow bool) {
	s.AllowPrivate = allow
	if s.Client != nil {
		s.Client.CloseIdleConnections()
	}
}

func (s *Sender) newTransport() *http.Transport {
	return &http.Transport{
		DialContext:           s.dialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          32,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   5 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
}

func (s *Sender) dialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	allowPrivate := s.AllowPrivate
	if v, ok := ctx.Value(allowPrivateKey{}).(bool); ok {
		allowPrivate = v
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	if strings.Contains(host, "%") {
		return nil, errBlockedAlways
	}
	clean := strings.ToLower(strings.TrimSuffix(host, "."))
	if clean == "" {
		return nil, errBlockedAlways
	}
	if !allowPrivate && isLocalhostName(clean) {
		return nil, errBlockedPrivate
	}
	var ips []netip.Addr
	if ip, err := netip.ParseAddr(host); err == nil {
		ips = []netip.Addr{ip}
	} else {
		if isNonCanonicalIPv4(clean) {
			return nil, errBlockedPrivate
		}
		res := s.Resolver
		if res == nil {
			res = net.DefaultResolver
		}
		ips, err = res.LookupNetIP(ctx, "ip", clean)
		if err != nil {
			return nil, err
		}
		if len(ips) == 0 {
			return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
		}
	}
	for _, ip := range ips {
		if err := checkAddr(ip, allowPrivate); err != nil {
			return nil, err
		}
	}
	var portNum uint16
	if p, err := strconv.ParseUint(port, 10, 16); err == nil && p > 0 {
		portNum = uint16(p)
	} else {
		n, err := net.LookupPort(network, port)
		if err != nil || n < 1 || n > 65535 {
			if err != nil {
				return nil, err
			}
			return nil, fmt.Errorf("invalid port %q", port)
		}
		portNum = uint16(n)
	}
	dialer := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}
	var lastErr error
	for _, ip := range ips {
		ap := netip.AddrPortFrom(ip.Unmap(), portNum)
		conn, err := dialer.DialContext(ctx, network, ap.String())
		if err == nil {
			return conn, nil
		}
		lastErr = err
		if ctx.Err() != nil {
			break
		}
	}
	return nil, lastErr
}

type textBody struct {
	Content string `json:"content"`
}

// Send delivers notices as one message.
func (s *Sender) Send(ctx context.Context, kind string, t Target, notices []Notice) error {
	return s.SendWith(ctx, kind, t, notices, s.AllowPrivate)
}

// SendWith delivers notices as one message, honouring allowPrivate for
// KindWebhook channels.
func (s *Sender) SendWith(ctx context.Context, kind string, t Target, notices []Notice, allowPrivate bool) error {
	effectiveAllow := (allowPrivate || s.AllowPrivate) && kind == KindWebhook
	if err := t.CheckWith(kind, effectiveAllow); err != nil {
		return err
	}
	text := Text(s.Site, notices)
	now := s.Now()
	target := t.URL
	header := http.Header{}
	var body any
	switch kind {
	case KindDingTalk:
		if t.Secret != "" {
			ts := strconv.FormatInt(now.UnixMilli(), 10)
			u, _ := url.Parse(target)
			q := u.Query()
			q.Set("timestamp", ts)
			q.Set("sign", base64.StdEncoding.EncodeToString(sign(t.Secret, ts+"\n"+t.Secret)))
			u.RawQuery = q.Encode()
			target = u.String()
		}
		body = map[string]any{"msgtype": "text", "text": textBody{text}}
	case KindWeCom:
		body = map[string]any{"msgtype": "text", "text": textBody{text}}
	case KindFeishu:
		m := map[string]any{"msg_type": "text", "content": map[string]string{"text": text}}
		if t.Secret != "" {
			// Feishu signs an empty message with timestamp and secret as the key.
			ts := strconv.FormatInt(now.Unix(), 10)
			m["timestamp"], m["sign"] = ts, base64.StdEncoding.EncodeToString(sign(ts+"\n"+t.Secret, ""))
		}
		body = m
	default:
		body = map[string]any{"source": "botguard", "site": s.Site, "text": text, "sent_at": now.Unix(), "alerts": notices}
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	if kind == KindWebhook && t.Secret != "" {
		ts := strconv.FormatInt(now.Unix(), 10)
		header.Set("X-BotGuard-Timestamp", ts)
		header.Set("X-BotGuard-Signature", hex.EncodeToString(sign(t.Secret, ts+"\n"+string(raw))))
	}
	reqCtx := context.WithValue(ctx, allowPrivateKey{}, effectiveAllow)
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, target, bytes.NewReader(raw))
	if err != nil {
		return errors.New("地址格式不正确")
	}
	header.Set("Content-Type", "application/json; charset=utf-8")
	header.Set("User-Agent", "BotGuard-Alert")
	req.Header = header
	client := s.Client
	if client == nil {
		client = &http.Client{
			Timeout:       8 * time.Second,
			Transport:     s.newTransport(),
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
	}
	resp, err := client.Do(req)
	if err != nil {
		return transportError(err)
	}
	defer resp.Body.Close()
	answer, readErr := io.ReadAll(io.LimitReader(resp.Body, 16<<10))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("对方返回 HTTP %d", resp.StatusCode)
	}
	if kind == KindWebhook {
		return nil
	}
	if readErr != nil {
		return errors.New("读取对方的响应失败")
	}
	return robotError(answer)
}

func sign(key, msg string) []byte {
	m := hmac.New(sha256.New, []byte(key))
	m.Write([]byte(msg))
	return m.Sum(nil)
}

// robotError reads a chat robot's answer: they report failures in the body
// with HTTP 200. DingTalk and WeCom use errcode, Feishu code.
func robotError(answer []byte) error {
	var a struct {
		ErrCode *int   `json:"errcode"`
		ErrMsg  string `json:"errmsg"`
		Code    *int   `json:"code"`
		Msg     string `json:"msg"`
	}
	if json.Unmarshal(answer, &a) != nil || (a.ErrCode == nil && a.Code == nil) {
		return errors.New("无法识别对方的响应")
	}
	if a.ErrCode != nil && *a.ErrCode != 0 {
		return fmt.Errorf("对方拒绝：%s（错误码 %d）", clip(a.ErrMsg, 200), *a.ErrCode)
	}
	if a.Code != nil && *a.Code != 0 {
		return fmt.Errorf("对方拒绝：%s（错误码 %d）", clip(a.Msg, 200), *a.Code)
	}
	return nil
}

// transportError describes a failed request. net/http's own error quotes
// the whole address, token included, so only its cause is looked at.
func transportError(err error) error {
	var blocked *blockedAddrError
	var ne net.Error
	var dns *net.DNSError
	switch {
	case errors.As(err, &blocked):
		return blocked
	case errors.As(err, &dns):
		return errors.New("无法解析对方的域名")
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &ne) && ne.Timeout():
		return errors.New("连接超时")
	case errors.Is(err, context.Canceled):
		return errors.New("发送被中断")
	}
	return errors.New("无法连接对方（网络不通、被拒绝或证书无效）")
}
