package live

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/net/websocket"

	"hachimi/internal/core"
)

const (
	maxPayloadBytes        = 32 * 1024 * 1024
	defaultDialTimeout     = 15 * time.Second
	defaultWriteTimeout    = 30 * time.Second
	defaultTCPKeepAlive    = 30 * time.Second
	sessionEventsBufferCap = 256
)

type resumptionKey struct {
	model string
	mode  core.LiveMode
}

type Dialer struct {
	mu        sync.RWMutex
	cfg       core.LiveConfig
	handles   map[resumptionKey]string
	tlsConfig *tls.Config
}

var _ core.LiveDialer = (*Dialer)(nil)

func NewDialer(cfg core.LiveConfig) *Dialer {
	d := &Dialer{
		handles: make(map[resumptionKey]string),
	}
	d.UpdateConfig(cfg)
	return d
}

func (d *Dialer) UpdateConfig(cfg core.LiveConfig) {
	if strings.TrimSpace(cfg.WSURL) == "" {
		cfg.WSURL = core.DefaultLiveWSURL
	}
	if strings.TrimSpace(cfg.Model) == "" {
		cfg.Model = core.DefaultLiveModel
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.cfg.APIKey != cfg.APIKey || d.cfg.WSURL != cfg.WSURL {
		d.handles = make(map[resumptionKey]string)
	}
	d.cfg = cfg
}

func (d *Dialer) Connect(ctx context.Context, params core.LiveConnectParams) (core.LiveSession, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	d.mu.RLock()
	cfg := d.cfg
	baseTLS := d.tlsConfig
	d.mu.RUnlock()

	rawModel := strings.TrimSpace(params.Model)
	if rawModel == "" {
		rawModel = cfg.Model
	}
	model := core.CanonicalLiveModel(rawModel)

	mode := params.Mode
	if mode == "" {
		mode = cfg.Mode
	}
	rKey := resumptionKey{model: model, mode: mode}
	prevHandle := d.getResumptionHandle(rKey)

	wsURL, err := buildWSURL(cfg.WSURL, cfg.APIKey)
	if err != nil {
		return nil, err
	}

	proxyURL, err := resolveProxyURL(wsURL, cfg.ProxyURL)
	if err != nil {
		return nil, err
	}

	sess, err := d.connectOnce(ctx, wsURL, proxyURL, baseTLS, model, params, rKey, prevHandle)
	if err != nil && prevHandle != "" && ctx.Err() == nil {
		d.clearResumptionHandleIfEqual(rKey, prevHandle)
		return d.connectOnce(ctx, wsURL, proxyURL, baseTLS, model, params, rKey, "")
	}
	return sess, err
}

func (d *Dialer) connectOnce(
	ctx context.Context,
	wsURL *url.URL,
	proxyURL *url.URL,
	baseTLS *tls.Config,
	model string,
	params core.LiveConnectParams,
	rKey resumptionKey,
	prevHandle string,
) (core.LiveSession, error) {
	useTLS := wsURL.Scheme == "wss"
	tlsCfg := buildClientTLSConfig(baseTLS, wsURL.Hostname())
	targetAddr := hostWithPort(wsURL, defaultPortForScheme(wsURL.Scheme))

	var netConn net.Conn
	var err error
	if proxyURL != nil {
		netConn, err = dialHTTPConnectTunnel(ctx, proxyURL, targetAddr, useTLS, tlsCfg)
	} else if useTLS {
		netConn, err = dialDirectTLS(ctx, targetAddr, tlsCfg)
	} else {
		nd := &net.Dialer{Timeout: defaultDialTimeout, KeepAlive: defaultTCPKeepAlive}
		netConn, err = nd.DialContext(ctx, "tcp", targetAddr)
	}
	if err != nil {
		return nil, err
	}

	originScheme := "http"
	if useTLS {
		originScheme = "https"
	}
	wsCfg, err := websocket.NewConfig(wsURL.String(), originScheme+"://"+wsURL.Host)
	if err != nil {
		_ = netConn.Close()
		return nil, err
	}

	handshakeDeadline := time.Now().Add(defaultDialTimeout)
	if dl, ok := ctx.Deadline(); ok && dl.Before(handshakeDeadline) {
		handshakeDeadline = dl
	}
	_ = netConn.SetDeadline(handshakeDeadline)

	wsConn, err := websocket.NewClient(wsCfg, netConn)
	if err != nil {
		_ = netConn.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, err
	}
	_ = netConn.SetDeadline(time.Time{})
	wsConn.MaxPayloadBytes = maxPayloadBytes

	setupMsg, nonBlocking := buildSetupMessage(model, wsURL.String(), params, prevHandle)
	sess := &session{
		conn:             wsConn,
		nonBlockingTools: nonBlocking,
		events:           make(chan core.LiveServerEvent, sessionEventsBufferCap),
		setupCh:          make(chan error, 1),
		closedCh:         make(chan struct{}),
		onResumptionHandle: func(handle string) {
			d.setResumptionHandle(rKey, handle)
		},
	}

	if err := sess.sendJSON(ctx, setupMsg); err != nil {
		_ = sess.Close()
		return nil, err
	}

	go sess.readLoop()

	select {
	case err := <-sess.setupCh:
		if err != nil {
			if prevHandle != "" {
				d.clearResumptionHandleIfEqual(rKey, prevHandle)
			}
			_ = sess.Close()
			return nil, err
		}
		return sess, nil
	case <-ctx.Done():
		_ = sess.Close()
		return nil, ctx.Err()
	}
}

func (d *Dialer) getResumptionHandle(key resumptionKey) string {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.handles[key]
}

func (d *Dialer) setResumptionHandle(key resumptionKey, handle string) {
	if handle == "" {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.handles[key] = handle
}

func (d *Dialer) clearResumptionHandleIfEqual(key resumptionKey, stale string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.handles[key] == stale {
		delete(d.handles, key)
	}
}

func buildWSURL(rawWSURL, apiKey string) (*url.URL, error) {
	trimmed := strings.TrimSpace(rawWSURL)
	if trimmed == "" {
		trimmed = core.DefaultLiveWSURL
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return nil, fmt.Errorf("live: invalid ws url: %w", err)
	}
	switch strings.ToLower(u.Scheme) {
	case "wss", "https":
		u.Scheme = "wss"
	case "ws", "http":
		u.Scheme = "ws"
	default:
		return nil, fmt.Errorf("live: unsupported ws scheme %q", u.Scheme)
	}
	if u.Host == "" {
		return nil, errors.New("live: missing host in ws url")
	}

	q := u.Query()
	key := strings.TrimSpace(apiKey)
	if !q.Has("key") {
		if key != "" {
			escaped := "key=" + url.QueryEscape(key)
			if u.RawQuery == "" {
				u.RawQuery = escaped
			} else {
				u.RawQuery += "&" + escaped
			}
		} else if strings.EqualFold(u.Hostname(), "generativelanguage.googleapis.com") && !q.Has("access_token") {
			return nil, errors.New("live: missing GEMINI_API_KEY")
		}
	}
	return u, nil
}

func resolveProxyURL(wsURL *url.URL, configuredProxy string) (*url.URL, error) {
	if p := strings.TrimSpace(configuredProxy); p != "" {
		if !strings.Contains(p, "://") {
			p = "http://" + p
		}
		pu, err := url.Parse(p)
		if err != nil {
			return nil, fmt.Errorf("live: invalid proxy url: %w", err)
		}
		if pu.Host == "" {
			return nil, fmt.Errorf("live: missing host in proxy url %q", configuredProxy)
		}
		return pu, nil
	}

	reqScheme := "http"
	if wsURL.Scheme == "wss" {
		reqScheme = "https"
	}
	req := &http.Request{
		Method: http.MethodGet,
		URL: &url.URL{
			Scheme: reqScheme,
			Host:   wsURL.Host,
			Path:   wsURL.Path,
		},
		Host: wsURL.Host,
	}
	return http.ProxyFromEnvironment(req)
}

func buildClientTLSConfig(base *tls.Config, serverName string) *tls.Config {
	var cfg *tls.Config
	if base != nil {
		cfg = base.Clone()
	} else {
		cfg = &tls.Config{}
	}
	if cfg.ServerName == "" {
		cfg.ServerName = serverName
	}
	if cfg.MinVersion == 0 {
		cfg.MinVersion = tls.VersionTLS12
	}
	return cfg
}

func defaultPortForScheme(scheme string) string {
	switch strings.ToLower(scheme) {
	case "wss", "https":
		return "443"
	default:
		return "80"
	}
}

func hostWithPort(u *url.URL, defaultPort string) string {
	if u.Port() != "" {
		return u.Host
	}
	return net.JoinHostPort(u.Hostname(), defaultPort)
}

func dialDirectTLS(ctx context.Context, targetAddr string, tlsCfg *tls.Config) (net.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	nd := &net.Dialer{
		Timeout:   defaultDialTimeout,
		KeepAlive: defaultTCPKeepAlive,
	}
	if dl, ok := ctx.Deadline(); ok {
		nd.Deadline = dl
	}
	conn, err := tls.DialWithDialer(nd, "tcp", targetAddr, tlsCfg)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return conn, nil
}

type bufferedConn struct {
	net.Conn
	br *bufio.Reader
}

func (c *bufferedConn) Read(p []byte) (int, error) {
	if c.br != nil && c.br.Buffered() > 0 {
		return c.br.Read(p)
	}
	return c.Conn.Read(p)
}

func dialHTTPConnectTunnel(ctx context.Context, proxyURL *url.URL, targetAddr string, useTLS bool, targetTLSCfg *tls.Config) (net.Conn, error) {
	scheme := strings.ToLower(proxyURL.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, fmt.Errorf("live: unsupported proxy scheme %q", proxyURL.Scheme)
	}

	proxyAddr := hostWithPort(proxyURL, defaultPortForScheme(scheme))
	nd := &net.Dialer{
		Timeout:   defaultDialTimeout,
		KeepAlive: defaultTCPKeepAlive,
	}
	rawConn, err := nd.DialContext(ctx, "tcp", proxyAddr)
	if err != nil {
		return nil, err
	}

	conn := rawConn
	if scheme == "https" {
		proxyTLS := tls.Client(rawConn, buildClientTLSConfig(nil, proxyURL.Hostname()))
		if err := proxyTLS.HandshakeContext(ctx); err != nil {
			_ = rawConn.Close()
			return nil, err
		}
		conn = proxyTLS
	}

	deadline := time.Now().Add(defaultDialTimeout)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	_ = conn.SetDeadline(deadline)

	stopCancelWatch := context.AfterFunc(ctx, func() {
		_ = conn.Close()
	})
	stopped := false
	defer func() {
		if !stopped {
			stopCancelWatch()
		}
	}()

	connectReq := &http.Request{
		Method: http.MethodConnect,
		URL:    &url.URL{Opaque: targetAddr},
		Host:   targetAddr,
		Header: make(http.Header),
	}
	if proxyURL.User != nil {
		creds := proxyURL.User.String()
		connectReq.Header.Set("Proxy-Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(creds)))
	}
	if err := connectReq.Write(conn); err != nil {
		_ = conn.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("live: write proxy CONNECT: %w", err)
	}

	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, connectReq)
	if err != nil {
		_ = conn.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("live: read proxy CONNECT response: %w", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_ = conn.Close()
		return nil, fmt.Errorf("live: proxy CONNECT %s failed: %s", targetAddr, resp.Status)
	}

	if br.Buffered() > 0 {
		conn = &bufferedConn{Conn: conn, br: br}
	}
	_ = conn.SetDeadline(time.Time{})

	if !useTLS {
		stopped = true
		if !stopCancelWatch() {
			_ = conn.Close()
			return nil, ctx.Err()
		}
		return conn, nil
	}

	tlsConn := tls.Client(conn, targetTLSCfg)
	if err := tlsConn.HandshakeContext(ctx); err != nil {
		_ = conn.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, err
	}
	stopped = true
	if !stopCancelWatch() {
		_ = tlsConn.Close()
		return nil, ctx.Err()
	}
	return tlsConn, nil
}

type session struct {
	conn               *websocket.Conn
	writeMu            sync.Mutex
	nonBlockingTools   bool
	events             chan core.LiveServerEvent
	setupCh            chan error
	setupOnce          sync.Once
	closeOnce          sync.Once
	closedCh           chan struct{}
	closed             atomic.Bool
	closeErr           error
	onResumptionHandle func(string)
}

var _ core.LiveSession = (*session)(nil)

func (s *session) SendInitialTurn(ctx context.Context, jpeg []byte, text string) error {
	return s.sendJSON(ctx, buildInitialTurnMessage(jpeg, text))
}

func (s *session) SendRealtimeVideo(ctx context.Context, jpeg []byte) error {
	if len(jpeg) == 0 {
		return nil
	}
	return s.sendJSON(ctx, wireClientMessage{
		RealtimeInput: &wireRealtimeInput{
			Video: &wireBlob{
				MimeType: "image/jpeg",
				Data:     base64.StdEncoding.EncodeToString(jpeg),
			},
		},
	})
}

func (s *session) SendRealtimeAudio(ctx context.Context, pcm16k []byte) error {
	if len(pcm16k) == 0 {
		return nil
	}
	return s.sendJSON(ctx, wireClientMessage{
		RealtimeInput: &wireRealtimeInput{
			Audio: &wireBlob{
				MimeType: "audio/pcm;rate=16000",
				Data:     base64.StdEncoding.EncodeToString(pcm16k),
			},
		},
	})
}

func (s *session) SendAudioStreamEnd(ctx context.Context) error {
	return s.sendJSON(ctx, wireClientMessage{
		RealtimeInput: &wireRealtimeInput{
			AudioStreamEnd: true,
		},
	})
}

func (s *session) SendRealtimeText(ctx context.Context, text string) error {
	t := text
	return s.sendJSON(ctx, wireClientMessage{
		RealtimeInput: &wireRealtimeInput{
			Text: &t,
		},
	})
}

func (s *session) SendToolResponses(ctx context.Context, responses []core.LiveToolResponse) error {
	if len(responses) == 0 {
		return nil
	}
	if err := s.sendJSON(ctx, buildToolResponseMessage(responses, s.nonBlockingTools)); err != nil {
		return err
	}
	if s.nonBlockingTools {
		if jpegs := collectResponseJPEGs(responses); len(jpegs) > 0 {
			return s.sendJSON(ctx, buildScreenUpdateTurnMessage(jpegs, formatScreenUpdateTrigger(responses)))
		}
	}
	return nil
}

func (s *session) Events() <-chan core.LiveServerEvent {
	return s.events
}

func (s *session) Close() error {
	s.closeOnce.Do(func() {
		s.closed.Store(true)
		close(s.closedCh)
		s.closeErr = s.conn.Close()
	})
	return s.closeErr
}

func (s *session) sendJSON(ctx context.Context, msg wireClientMessage) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.closed.Load() {
		return net.ErrClosed
	}

	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	if err := ctx.Err(); err != nil {
		return err
	}
	if s.closed.Load() {
		return net.ErrClosed
	}

	deadline := time.Now().Add(defaultWriteTimeout)
	if dl, ok := ctx.Deadline(); ok {
		deadline = dl
	}
	_ = s.conn.SetWriteDeadline(deadline)

	var deadlineMu sync.Mutex
	writing := true
	stopCancelWatch := context.AfterFunc(ctx, func() {
		deadlineMu.Lock()
		defer deadlineMu.Unlock()
		if writing {
			_ = s.conn.SetWriteDeadline(time.Now())
		}
	})
	err := websocket.JSON.Send(s.conn, msg)
	if !stopCancelWatch() {
		deadlineMu.Lock()
		writing = false
		deadlineMu.Unlock()
	}

	if !s.closed.Load() {
		_ = s.conn.SetWriteDeadline(time.Time{})
	}
	if err != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

func (s *session) completeSetup(err error) {
	s.setupOnce.Do(func() {
		s.setupCh <- err
	})
}

func (s *session) emit(ev core.LiveServerEvent) bool {
	select {
	case s.events <- ev:
		return true
	case <-s.closedCh:
		return false
	}
}

func (s *session) readLoop() {
	defer close(s.events)

	setupSeen := false
	for {
		var raw wireServerMessage
		if err := websocket.JSON.Receive(s.conn, &raw); err != nil {
			if errors.Is(err, io.EOF) && !setupSeen {
				err = io.ErrUnexpectedEOF
			}
			s.completeSetup(err)
			if !s.closed.Load() {
				s.emit(core.LiveServerEvent{Err: err})
				_ = s.Close()
			}
			return
		}

		ev, hasEvent, newHandle, rpcErr := parseServerMessage(raw)
		if newHandle != "" && s.onResumptionHandle != nil {
			s.onResumptionHandle(newHandle)
		}
		if rpcErr != nil {
			s.completeSetup(rpcErr)
			if setupSeen && !s.closed.Load() {
				s.emit(core.LiveServerEvent{Err: rpcErr})
			}
			_ = s.Close()
			return
		}

		if ev.SetupComplete {
			setupSeen = true
			if !s.emit(ev) {
				s.completeSetup(net.ErrClosed)
				return
			}
			s.completeSetup(nil)
			continue
		}

		if hasEvent {
			if !s.emit(ev) {
				return
			}
		}
	}
}
