package sagemcom

import (
	"context"
	"crypto/rand"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
)

const (
	requestOK          = 16777216
	actionOK           = 16777238
	requestActionError = 16777236
	invalidSession     = 16777219
	sessionTimeout     = 16777220
	sessionLogout      = 16777221
)

var ErrSession = errors.New("router session expired")
var ErrAuthentication = errors.New("router authentication failed")

type apiError struct {
	Code int `json:"code"`
}
type callback struct {
	Result     apiError `json:"result"`
	Parameters struct {
		Value json.RawMessage `json:"value"`
		ID    json.RawMessage `json:"id"`
		Nonce string          `json:"nonce"`
	} `json:"parameters"`
}
type actionReply struct {
	ID        int        `json:"id"`
	Error     apiError   `json:"error"`
	Callbacks []callback `json:"callbacks"`
}
type reply struct {
	Error   apiError      `json:"error"`
	Actions []actionReply `json:"actions"`
	Auth    struct {
		Token string `json:"token"`
	} `json:"auth"`
}
type action struct {
	ID         int    `json:"id"`
	Method     string `json:"method"`
	XPath      string `json:"xpath,omitempty"`
	Parameters any    `json:"parameters,omitempty"`
}

type Client struct {
	mu                           sync.Mutex
	base, username, passwordHash string
	session, nonce, token        string
	index                        uint64
	http                         *http.Client
}

func New(base, username, password string) *Client {
	return &Client{base: strings.TrimRight(base, "/"), username: username, passwordHash: hash(password), session: "0",
		http: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

func hash(s string) string { v := sha512.Sum512([]byte(s)); return hex.EncodeToString(v[:]) }

func (c *Client) request(ctx context.Context, actions []action) (reply, error) {
	for i := range actions {
		actions[i].ID = i
	}
	n, err := rand.Int(rand.Reader, big.NewInt(4294967295))
	if err != nil {
		return reply{}, fmt.Errorf("generate nonce: %w", err)
	}
	id := c.index
	c.index++
	auth := c.token
	if auth == "" {
		auth = hash(hash(c.username+":"+c.nonce+":"+c.passwordHash) + ":" + strconv.FormatUint(id, 10) + ":" + n.String() + ":JSON:/cgi/json-req")
	}
	body, err := json.Marshal(map[string]any{"request": map[string]any{"id": id, "session-id": c.session, "priority": false, "cnonce": n.Uint64(), "auth-key": auth, "actions": actions}})
	if err != nil {
		return reply{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/cgi/json-req", strings.NewReader(url.Values{"req": {string(body)}}.Encode()))
	if err != nil {
		return reply{}, errors.New("invalid router request")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := c.http.Do(req)
	if err != nil {
		return reply{}, fmt.Errorf("router request failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return reply{}, fmt.Errorf("router returned HTTP status %d", resp.StatusCode)
	}
	const max = 4 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, max+1))
	if err != nil || len(data) > max {
		return reply{}, errors.New("router response could not be read or exceeded size limit")
	}
	var result struct {
		Reply reply `json:"reply"`
	}
	if err := json.Unmarshal(data, &result); err != nil {
		return reply{}, errors.New("invalid router JSON response")
	}
	r := result.Reply
	switch r.Error.Code {
	case invalidSession, sessionTimeout, sessionLogout:
		return r, ErrSession
	case requestOK, requestActionError:
		return r, nil
	default:
		return r, fmt.Errorf("router request error code %d", r.Error.Code)
	}
}

func (c *Client) login(ctx context.Context) error {
	c.session, c.nonce, c.token, c.index = "0", "", "", 0
	params := map[string]any{"user": c.username, "persistent": "true", "session-options": map[string]any{
		"nss":              []map[string]string{{"name": "gtw", "uri": "http://sagemcom.com/gateway-data"}},
		"context-flags":    map[string]bool{"get-content-name": true, "local-time": true},
		"capability-depth": 1, "capability-flags": map[string]bool{"name": true},
		"time-format": "ISO_8601", "jwt-auth": "true",
	}}
	r, err := c.request(ctx, []action{{Method: "logIn", Parameters: params}})
	if err != nil {
		return fmt.Errorf("%w: %w", ErrAuthentication, err)
	}
	if len(r.Actions) != 1 || r.Actions[0].Error.Code != actionOK || len(r.Actions[0].Callbacks) == 0 || r.Actions[0].Callbacks[0].Result.Code != actionOK {
		return ErrAuthentication
	}
	cb := r.Actions[0].Callbacks[0]
	var id string
	if json.Unmarshal(cb.Parameters.ID, &id) != nil {
		var num json.Number
		if json.Unmarshal(cb.Parameters.ID, &num) != nil {
			return ErrAuthentication
		}
		id = num.String()
	}
	if id == "" || id == "0" {
		return ErrAuthentication
	}
	c.session, c.nonce, c.token = id, cb.Parameters.Nonce, r.Auth.Token
	return nil
}

// Read returns successful values and errors by path, allowing partial results.
func (c *Client) Read(ctx context.Context, paths []string) (map[string]json.RawMessage, map[string]error, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.session == "0" {
		if err := c.login(ctx); err != nil {
			return nil, nil, err
		}
	}
	actions := make([]action, len(paths))
	for i, p := range paths {
		actions[i] = action{Method: "getValue", XPath: p}
	}
	r, err := c.request(ctx, actions)
	if errors.Is(err, ErrSession) {
		if err = c.login(ctx); err != nil {
			return nil, nil, err
		}
		r, err = c.request(ctx, actions)
	}
	if err != nil {
		return nil, nil, err
	}
	values := make(map[string]json.RawMessage)
	failures := make(map[string]error)
	for _, p := range paths {
		failures[p] = errors.New("missing response")
	}
	for _, a := range r.Actions {
		if a.ID < 0 || a.ID >= len(paths) {
			continue
		}
		p := paths[a.ID]
		if a.Error.Code != actionOK || len(a.Callbacks) == 0 || a.Callbacks[0].Result.Code != actionOK {
			failures[p] = fmt.Errorf("router action error code %d", a.Error.Code)
			continue
		}
		v := a.Callbacks[0].Parameters.Value
		if len(v) == 0 || string(v) == "null" {
			failures[p] = errors.New("missing value")
			continue
		}
		values[p] = v
		delete(failures, p)
	}
	return values, failures, nil
}

func (c *Client) Close(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.session == "0" {
		return nil
	}
	_, err := c.request(ctx, []action{{Method: "logOut"}})
	c.session, c.nonce, c.token = "0", "", ""
	return err
}
