// Package tplink reads router and EasyMesh status from the Archer web API.
package tplink

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

const (
	luci        = "/cgi-bin/luci/;stok="
	maxResponse = 1 << 20
)

var ErrLoginRejected = errors.New("router rejected the login")

var (
	errLoginLocked    = errors.New("router reports that the login attempt limit was reached")
	errLoginConflict  = errors.New("router reports another administrator session")
	errLoginForbidden = errors.New("router refused the login request (HTTP 403) without a recognized reason")
)

// AuthenticationRejected reports failures for which unattended login retries
// should pause. A concurrent administrator session remains retryable.
func AuthenticationRejected(err error) bool {
	return errors.Is(err, ErrLoginRejected) || errors.Is(err, errLoginLocked) || errors.Is(err, errLoginForbidden)
}

// Client targets the SG CLS L1 STAGE2 protocol over the private IPv4 or IPv6 LAN.
// Use one poller per router because the web UI can limit concurrent sessions.
type Client struct {
	base   string
	http   *http.Client
	active atomic.Bool
}

// New returns a client for an HTTP management address such as 192.168.1.1:80.
func New(address string) (*Client, error) {
	host, port, err := net.SplitHostPort(address)
	ip, ipErr := netip.ParseAddr(host)
	portNumber, portErr := strconv.ParseUint(port, 10, 16)
	if err != nil || ipErr != nil || ip.Zone() != "" || !ip.Unmap().IsPrivate() || portErr != nil || portNumber == 0 {
		return nil, errors.New("enter a private IP address and management port")
	}
	authority := net.JoinHostPort(ip.Unmap().String(), strconv.FormatUint(portNumber, 10))
	if portNumber == 80 {
		// Match the browser's Origin and Referer, which omit the default port.
		authority = strings.TrimSuffix(authority, ":80")
	}
	transport := &http.Transport{DisableKeepAlives: true}
	return &Client{
		base: "http://" + authority,
		http: &http.Client{
			Transport: transport, Timeout: 4 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

// CheckCompatibility checks the public certification, keys, and sequence
// before an authenticated test.
func (c *Client) CheckCompatibility(ctx context.Context) error {
	_, err := c.handshake(ctx)
	return err
}

type handshake struct {
	passwordKey, signatureKey *rsa.PublicKey
	sequence                  uint64
}

func (c *Client) handshake(ctx context.Context) (handshake, error) {
	var config struct {
		Certifications []string `json:"certification"`
	}
	if err := c.public(ctx, "/device_config?form=config", "operation=read", &config); err != nil {
		return handshake{}, fmt.Errorf("read router certification: %w", err)
	}
	if !slices.Contains(config.Certifications, "SG CLS L1 STAGE2") {
		return handshake{}, errors.New("router does not advertise the supported SG login protocol")
	}
	var credentials struct {
		Key []string `json:"password"`
	}
	if err := c.public(ctx, "/login?form=keys", "operation=read", &credentials); err != nil {
		return handshake{}, fmt.Errorf("read password key: %w", err)
	}
	passwordKey, err := parsePublicKey(credentials.Key)
	if err != nil {
		return handshake{}, fmt.Errorf("read password key: %w", err)
	}
	var exchange struct {
		Key      []string    `json:"key"`
		Sequence json.Number `json:"seq"`
	}
	if err := c.public(ctx, "/login?form=auth", "operation=read", &exchange); err != nil {
		return handshake{}, fmt.Errorf("read session key: %w", err)
	}
	signatureKey, err := parsePublicKey(exchange.Key)
	if err != nil {
		return handshake{}, fmt.Errorf("read session key: %w", err)
	}
	sequence, err := strconv.ParseUint(exchange.Sequence.String(), 10, 53)
	if err != nil || sequence == 0 || sequence > (1<<53)-maxResponse-1 {
		return handshake{}, errors.New("router supplied an invalid session sequence")
	}
	return handshake{passwordKey: passwordKey, signatureKey: signatureKey, sequence: sequence}, nil
}

// Read uses the local router password and makes one login attempt. A snapshot
// can contain partial results if one of the reads or session cleanup fails.
func (c *Client) Read(ctx context.Context, password []byte) (snapshot Snapshot, err error) {
	return c.read(ctx, password, false)
}

// ReadDetails adds firmware, forwarding rules, and a bounded system log sample.
func (c *Client) ReadDetails(ctx context.Context, password []byte) (Snapshot, error) {
	return c.read(ctx, password, true)
}

func (c *Client) read(ctx context.Context, password []byte, details bool) (snapshot Snapshot, err error) {
	if !c.active.CompareAndSwap(false, true) {
		return Snapshot{}, errors.New("a router session is already active")
	}
	defer c.active.Store(false)
	session, err := c.login(ctx, password)
	if err != nil {
		return Snapshot{}, err
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		if logoutErr := c.encrypted(cleanup, session, "/admin/system?form=logout", "operation=write", nil); logoutErr != nil {
			err = errors.Join(err, fmt.Errorf("close router session: %w", logoutErr))
		}
	}()

	var status statusResponse
	if statusErr := c.encrypted(ctx, session, "/admin/status?form=all", "operation=read", &status); statusErr != nil {
		err = fmt.Errorf("read router status: %w", statusErr)
	} else {
		snapshot.Router = status.summary()
	}
	var nodes []meshNodeResponse
	if meshErr := c.encrypted(ctx, session, "/admin/easymesh_network?form=get_mesh_device_list_all", "operation=read", &nodes); meshErr != nil {
		err = errors.Join(err, fmt.Errorf("read EasyMesh nodes: %w", meshErr))
	} else {
		snapshot.Mesh = make([]MeshNode, 0, len(nodes))
		for _, node := range nodes {
			snapshot.Mesh = append(snapshot.Mesh, node.summary())
		}
	}
	if details {
		err = errors.Join(err, c.readDetails(ctx, session, &snapshot, nodes))
	}
	return snapshot, err
}

type routerSession struct {
	crypto sessionCrypto
	token  string
	cookie *http.Cookie
}

func (c *Client) login(ctx context.Context, password []byte) (*routerSession, error) {
	if len(password) == 0 {
		return nil, errors.New("local router password is required")
	}
	keys, err := c.handshake(ctx)
	if err != nil {
		return nil, err
	}
	crypto, err := newSessionCrypto(keys.sequence)
	if err != nil {
		return nil, err
	}
	wrappedPassword, err := rsa.EncryptPKCS1v15(rand.Reader, keys.passwordKey, password)
	if err != nil {
		return nil, errors.New("could not encrypt the local router password")
	}
	data := crypto.encrypt("operation=login&password=" + hex.EncodeToString(wrappedPassword))
	hash := sha256.New()
	_, _ = hash.Write([]byte("admin"))
	_, _ = hash.Write(password)
	form, err := crypto.loginForm(keys.signatureKey, hex.EncodeToString(hash.Sum(nil)), data)
	if err != nil {
		return nil, err
	}
	// Leave the confirmation field unset, as the browser does on its first try.
	// A login conflict must not evict an active administrator session.
	response, cookies, err := c.post(ctx, luci+"/login?form=login", form, nil)
	var status httpStatusError
	forbidden := errors.As(err, &status) && status == http.StatusForbidden
	if err != nil && !forbidden {
		return nil, fmt.Errorf("log in to router: %w", err)
	}
	var result struct {
		Token string `json:"stok"`
	}
	decodeErr := crypto.decode(response, &result)
	switch {
	case errors.Is(decodeErr, errLoginLocked), errors.Is(decodeErr, errLoginConflict):
		return nil, decodeErr
	case errors.Is(decodeErr, errRejected):
		return nil, ErrLoginRejected
	case forbidden:
		return nil, errLoginForbidden
	case decodeErr != nil:
		return nil, fmt.Errorf("read router login response: %w", decodeErr)
	}
	if len(result.Token) == 0 || len(result.Token) > 128 || strings.ContainsFunc(result.Token, func(ch rune) bool {
		return !(ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9' || ch == '_' || ch == '-')
	}) {
		return nil, errors.New("router returned an invalid session token")
	}
	session := &routerSession{crypto: crypto, token: result.Token}
	for _, cookie := range cookies {
		if cookie.Name == "sysauth" && cookie.Value != "" {
			session.cookie = &http.Cookie{Name: cookie.Name, Value: cookie.Value}
			break
		}
	}
	return session, nil
}

func (c *Client) public(ctx context.Context, path, body string, result any) error {
	response, _, err := c.post(ctx, luci+path, body, nil)
	if err != nil {
		return err
	}
	return decodeEnvelope(response, result)
}

func (c *Client) encrypted(ctx context.Context, session *routerSession, path, body string, result any) error {
	response, _, err := c.post(ctx, luci+session.token+path, session.crypto.requestForm(body), session.cookie)
	if err != nil {
		return err
	}
	if result == nil && len(bytes.TrimSpace(response)) == 0 {
		return nil
	}
	return session.crypto.decode(response, result)
}

func (c *Client) post(ctx context.Context, path, body string, cookie *http.Cookie) ([]byte, []*http.Cookie, error) {
	// An opaque reader prevents implicit body replay by net/http.
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+path, io.NopCloser(strings.NewReader(body)))
	if err != nil {
		return nil, nil, errors.New("could not create router request")
	}
	req.ContentLength = int64(len(body))
	if body == "" {
		req.Body = http.NoBody
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Cache-Control", "no-cache")
	req.Header.Set("Origin", c.base)
	req.Header.Set("Referer", c.base+"/webpages/index.html")
	if cookie != nil {
		req.AddCookie(cookie)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		// The original transport error can contain a URL with a session token.
		return nil, nil, errors.New("could not reach router management interface")
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if resp.StatusCode != http.StatusOK {
		if err != nil || len(data) > maxResponse {
			data = nil
		}
		return data, nil, httpStatusError(resp.StatusCode)
	}
	if err != nil || len(data) > maxResponse {
		return nil, nil, errors.New("could not read bounded router response")
	}
	return data, resp.Cookies(), nil
}

type httpStatusError int

func (e httpStatusError) Error() string {
	return fmt.Sprintf("router returned HTTP %d", e)
}

var errRejected = errors.New("router rejected the request")

func decodeEnvelope(raw []byte, target any) error {
	var envelope struct {
		Success *bool           `json:"success"`
		Data    json.RawMessage `json:"data"`
		Code    string          `json:"errorcode"`
	}
	if json.Unmarshal(raw, &envelope) != nil || envelope.Success == nil {
		return errors.New("router returned an invalid response envelope")
	}
	if !*envelope.Success {
		if envelope.Code == "" {
			var detail struct {
				Code string `json:"errorcode"`
			}
			_ = json.Unmarshal(envelope.Data, &detail)
			envelope.Code = detail.Code
		}
		switch envelope.Code {
		case "exceeded max attempts":
			return errLoginLocked
		case "user conflict", "multiple login":
			return errLoginConflict
		}
		return errRejected
	}
	if target != nil && (len(envelope.Data) == 0 || bytes.Equal(envelope.Data, []byte("null")) || json.Unmarshal(envelope.Data, target) != nil) {
		return errors.New("router returned an invalid data payload")
	}
	return nil
}
