package dingtalk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	apiBaseURL       = "https://api.dingtalk.com"
	tokenPath        = "/v1.0/oauth2/accessToken"
	accessTokenName  = "x-acs-dingtalk-access-token"
	requestTimeout   = 10 * time.Second
	operationTimeout = 15 * time.Second
	maxResponseSize  = 1 << 20
)

var (
	ErrAuthentication      = errors.New("DingTalk application authentication failed")
	ErrCardAlreadyExists   = errors.New("DingTalk card instance already exists")
	ErrCardNotFound        = errors.New("DingTalk card instance does not exist")
	ErrDeliveryUnconfirmed = errors.New("DingTalk card delivery could not be confirmed")
)

// Client holds an application-scoped token cache. It is safe to use concurrently.
type Client struct {
	clientID     string
	clientSecret string
	baseURL      string
	http         *http.Client

	mu         sync.Mutex
	token      *token
	refreshing *tokenRefresh
}

type token struct {
	value        string
	refreshAfter time.Time
}

type tokenRefresh struct {
	done  chan struct{}
	token *token
	err   error
}

// New creates a client for a DingTalk enterprise internal application.
func New(clientID, clientSecret string) *Client {
	return &Client{
		clientID:     clientID,
		clientSecret: clientSecret,
		baseURL:      apiBaseURL,
		http: &http.Client{
			Timeout: requestTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

// Check obtains an application access token. It performs no card operations.
func (c *Client) Check(ctx context.Context) error {
	_, err := c.accessToken(ctx)
	return err
}

func (c *Client) accessToken(ctx context.Context) (*token, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(c.clientID) == "" || strings.TrimSpace(c.clientSecret) == "" {
		return nil, fmt.Errorf("%w: client ID and secret are required", ErrAuthentication)
	}

	c.mu.Lock()
	if current := c.token; current != nil && time.Now().Before(current.refreshAfter) {
		c.mu.Unlock()
		return current, nil
	}
	if refresh := c.refreshing; refresh != nil {
		c.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-refresh.done:
			return refresh.token, refresh.err
		}
	}
	refresh := &tokenRefresh{done: make(chan struct{})}
	c.refreshing = refresh
	c.mu.Unlock()

	refresh.token, refresh.err = c.fetchToken(ctx)
	c.mu.Lock()
	c.token = refresh.token
	c.refreshing = nil
	close(refresh.done)
	c.mu.Unlock()
	return refresh.token, refresh.err
}

func (c *Client) fetchToken(ctx context.Context) (*token, error) {
	request := struct {
		AppKey    string `json:"appKey"`
		AppSecret string `json:"appSecret"`
	}{AppKey: c.clientID, AppSecret: c.clientSecret}

	started := time.Now()
	response, err := c.call(ctx, "obtain an access token", http.MethodPost, tokenPath, "", request)
	if err != nil {
		if errors.Is(err, ErrAuthentication) {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %w", ErrAuthentication, err)
	}
	if response.AccessToken == "" || strings.ContainsAny(response.AccessToken, "\r\n\t ") ||
		response.ExpireIn <= 0 || response.ExpireIn > int64(math.MaxInt64)/int64(time.Second) {
		return nil, fmt.Errorf("%w: invalid access token response", ErrAuthentication)
	}
	lifetime := time.Duration(response.ExpireIn) * time.Second
	return &token{
		value:        response.AccessToken,
		refreshAfter: started.Add(lifetime - min(time.Minute, lifetime/10)),
	}, nil
}

func (c *Client) invalidateToken(rejected *token) {
	c.mu.Lock()
	defer c.mu.Unlock()
	// Token values may be identical even when they come from two separate refreshes.
	if c.token == rejected {
		c.token = nil
	}
}

type apiResponse struct {
	Success     *bool           `json:"success"`
	Code        json.RawMessage `json:"code"`
	ErrCode     json.RawMessage `json:"errcode"`
	Result      json.RawMessage `json:"result"`
	AccessToken string          `json:"accessToken"`
	ExpireIn    int64           `json:"expireIn"`
}

func (c *Client) call(ctx context.Context, operation, method, path, accessToken string, payload any) (apiResponse, error) {
	var response apiResponse
	body, err := json.Marshal(payload)
	if err != nil {
		return response, fmt.Errorf("DingTalk could not encode the request to %s", operation)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, bytes.NewReader(body))
	if err != nil {
		return response, fmt.Errorf("DingTalk could not build the request to %s", operation)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if accessToken != "" {
		req.Header.Set(accessTokenName, accessToken)
	}

	res, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return response, ctx.Err()
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return response, fmt.Errorf("DingTalk request to %s timed out: %w", operation, context.DeadlineExceeded)
		}
		return response, fmt.Errorf("DingTalk request to %s failed", operation)
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 && res.StatusCode < 400 {
		return response, fmt.Errorf("DingTalk returned an unexpected redirect while trying to %s", operation)
	}
	if res.StatusCode == http.StatusUnauthorized {
		return response, fmt.Errorf("%w while trying to %s (HTTP 401)", ErrAuthentication, operation)
	}

	data, err := io.ReadAll(io.LimitReader(res.Body, maxResponseSize+1))
	if ctx.Err() != nil {
		return response, ctx.Err()
	}
	if err != nil || len(data) > maxResponseSize || json.Unmarshal(data, &response) != nil {
		return response, fmt.Errorf("DingTalk returned an invalid response while trying to %s (HTTP %d)", operation, res.StatusCode)
	}
	code := failureCode(response.Code)
	if code == "" {
		code = failureCode(response.ErrCode)
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 || code != "" || (response.Success != nil && !*response.Success) {
		return response, responseError(operation, res.StatusCode, code)
	}
	return response, nil
}

func failureCode(raw json.RawMessage) string {
	switch string(raw) {
	case "", "null", "0":
		return ""
	}
	var code string
	if json.Unmarshal(raw, &code) == nil {
		if code == "0" {
			return ""
		}
		return code
	}
	return string(raw)
}

func responseError(operation string, status int, code string) error {
	switch code {
	case "InvalidAuthentication", "invalidAccessToken", "40014", "42001", "invalidClientIdOrSecret":
		return fmt.Errorf("%w while trying to %s (HTTP %d)", ErrAuthentication, operation, status)
	case "param.cardAlreadyExist":
		return fmt.Errorf("%w while trying to %s (HTTP %d)", ErrCardAlreadyExists, operation, status)
	case "param.cardNotExist":
		return fmt.Errorf("%w while trying to %s (HTTP %d)", ErrCardNotFound, operation, status)
	case "Forbidden.AccessDenied.AccessTokenPermissionDenied", "Forbidden.AccessDenied.IpNotInWhiteList",
		"param.templateNotExist", "param.templateUnpublished", "param.contentUnsafe", "param.openSpaceIdInvalid",
		"param.openSpaceModelInvalid", "param.openDeliverModelError", "system.busy":
		return fmt.Errorf("DingTalk could not %s (HTTP %d, %s)", operation, status, code)
	default:
		// Response messages and unknown codes can contain data from the request.
		return fmt.Errorf("DingTalk could not %s (HTTP %d)", operation, status)
	}
}
