// Package plugin implements the Grafana app backend. Only the signed alert
// endpoint accepts a non-admin caller. Messaging credentials stay in Grafana.
package plugin

import (
	"context"
	"crypto/hmac"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/grafana/grafana-plugin-sdk-go/backend"
	"github.com/grafana/grafana-plugin-sdk-go/backend/app"
	"github.com/grafana/grafana-plugin-sdk-go/backend/instancemgmt"
	"github.com/sqkkyzx/grafana-dingtalk-app/internal/delivery"
	"github.com/sqkkyzx/grafana-dingtalk-app/internal/dingtalk"
)

type CardClient interface {
	Send(context.Context, bool, string, string, string, map[string]string) error
	Check(context.Context) error
}

type instance struct {
	cfg    settings
	secret string
	client CardClient
	dir    string

	mu     sync.Mutex
	org    int64
	store  *delivery.Store
	wake   chan struct{}
	done   chan struct{}
	cancel context.CancelFunc
	closed bool
	paused bool
}

func Factory(newClient func(string, string) CardClient) app.InstanceFactoryFunc {
	return func(_ context.Context, s backend.AppInstanceSettings) (instancemgmt.Instance, error) {
		cfg := settings{RetentionDays: 30, RepeatMode: "update"}
		if len(s.JSONData) > 0 && json.Unmarshal(s.JSONData, &cfg) != nil {
			return nil, errors.New("invalid DingTalk app settings")
		}
		// Set data_dir in [plugin.sqkkyzx-dingtalk-app]. A caller cannot choose a path.
		dir := os.Getenv("GF_PLUGIN_DATA_DIR")
		if dir == "" {
			dir = "/var/lib/grafana/" + ID
		}
		if !filepath.IsAbs(dir) {
			return nil, errors.New("data_dir must be an absolute path")
		}
		p := &instance{cfg: cfg, secret: s.DecryptedSecureJSONData["hmacSecret"], dir: dir,
			wake: make(chan struct{}, 1)}
		if cfg.ClientID != "" && s.DecryptedSecureJSONData["clientSecret"] != "" {
			p.client = newClient(cfg.ClientID, s.DecryptedSecureJSONData["clientSecret"])
		}
		return p, nil
	}
}

func (p *instance) ready() error {
	if p.client == nil || !secretPattern.MatchString(p.secret) {
		return errors.New("请保存应用凭证和至少 32 个可打印 ASCII 字符的 HMAC 密钥。")
	}
	return p.cfg.validate()
}

func (p *instance) start(org int64) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed || p.paused || org <= 0 || (p.store != nil && org != p.org) {
		return errors.New("invalid organization or closed instance")
	}
	if p.store == nil {
		if err := os.MkdirAll(p.dir, 0700); err != nil {
			return err
		}
		db, err := delivery.Open(filepath.Join(p.dir, fmt.Sprintf("org-%d.db", org)))
		if err != nil {
			return err
		}
		p.store, p.org = db, org
	}
	if p.cancel != nil {
		return nil
	}
	p.done = make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	p.cancel = cancel
	go p.run(ctx)
	return nil
}

func (p *instance) Dispose() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return
	}
	p.closed = true
	p.stopLocked()
	if p.store != nil {
		p.store.Close()
	}
}

func (p *instance) stopLocked() {
	if p.cancel != nil {
		p.cancel()
		<-p.done
		p.cancel = nil
	}
}

// Grafana can retain an old SDK instance until the next resource call.
// Quiesce it before the settings page changes the configuration.
func (p *instance) setPaused(pause bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.paused = pause
	if pause {
		p.stopLocked()
	}
}

func (p *instance) signal() {
	select {
	case p.wake <- struct{}{}:
	default:
	}
}

func (p *instance) send(ctx context.Context, create bool, e delivery.Event) error {
	// Do not reroute older queued messages when a channel is removed or replaced.
	for _, ch := range p.cfg.Channels {
		if ch.ID == e.Channel && ch.GroupID == e.GroupID && ch.TemplateID == e.TemplateID && p.cfg.ClientID == e.ClientID {
			err := p.client.Send(ctx, create, e.GroupID, e.TemplateID, e.ID, e.Fields)
			switch {
			case errors.Is(err, dingtalk.ErrCardAlreadyExists):
				return delivery.ErrCardAlreadyExists
			case errors.Is(err, dingtalk.ErrCardNotFound):
				return delivery.ErrCardMissing
			case errors.Is(err, dingtalk.ErrAuthentication):
				return delivery.ErrTokenFailed
			case errors.Is(err, dingtalk.ErrDeliveryUnconfirmed):
				return delivery.ErrOutcomeUnknown
			}
			return err
		}
	}
	return delivery.ErrTargetChanged
}

func (p *instance) run(ctx context.Context) {
	defer close(p.done)
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	var nextPrune time.Time
	for ctx.Err() == nil {
		if now := time.Now(); now.After(nextPrune) {
			if err := p.store.Prune(ctx, now.AddDate(0, 0, -p.cfg.RetentionDays)); err != nil && ctx.Err() == nil {
				backend.Logger.Warn("Cannot expire old card records")
			}
			nextPrune = now.Add(time.Hour)
		}
		more, err := p.store.ProcessOne(ctx, p.send)
		if err == nil && more {
			continue
		}
		if err != nil && ctx.Err() == nil {
			backend.Logger.Error("Cannot process card queue")
		}
		select {
		case <-ctx.Done():
			return
		case <-p.wake:
		case <-tick.C:
		}
	}
}

func (p *instance) CheckHealth(_ context.Context, r *backend.CheckHealthRequest) (*backend.CheckHealthResult, error) {
	result := &backend.CheckHealthResult{Status: backend.HealthStatusError, Message: "请检查应用配置与数据目录。"}
	if p.ready() == nil && p.start(r.PluginContext.OrgID) == nil {
		result.Status, result.Message = backend.HealthStatusOk, "本地通知队列已就绪。"
	}
	return result, nil
}

type response map[string]any

func (p *instance) CallResource(ctx context.Context, r *backend.CallResourceRequest, sender backend.CallResourceResponseSender) error {
	status, body := p.route(ctx, r)
	data, err := json.Marshal(body)
	if err != nil {
		return err
	}
	return sender.Send(&backend.CallResourceResponse{
		Status: status, Body: data, Headers: map[string][]string{"Content-Type": {"application/json; charset=utf-8"}, "Cache-Control": {"no-store"}},
	})
}

func (p *instance) route(ctx context.Context, r *backend.CallResourceRequest) (int, response) {
	path := strings.TrimPrefix(r.Path, "/")
	method := http.MethodPost
	if path == "records" || path == "ingress-identity" {
		method = http.MethodGet
	}
	if r.Method != method {
		return 405, response{"message": "请求方法不支持。"}
	}
	if len(r.Body) > maxBody {
		return 413, response{"message": "请求体过大。"}
	}
	org := r.PluginContext.OrgID
	now := time.Now()
	ok := response{"ok": true}
	if path == "ingress-identity" || path == "alerts" {
		user := r.PluginContext.User
		if org <= 0 || user == nil || (user.Role != "Viewer" && user.Role != "None") {
			return 403, response{"message": "请使用低权限服务账号令牌。"}
		}
		if path == "ingress-identity" {
			return 200, response{"ok": true, "orgId": org}
		}
		if !authenticate(r.GetHTTPHeaders(), r.Body, p.secret, now) {
			return 401, response{"message": "通知签名无效或已过期。"}
		}
	} else {
		if r.PluginContext.User == nil || r.PluginContext.User.Role != "Admin" {
			return 403, response{"message": "仅组织管理员可操作。"}
		}
		switch path {
		case "pause":
			p.setPaused(true)
			return 200, ok
		case "resume":
			p.setPaused(false)
		case "check":
			if p.client == nil {
				return 400, response{"message": "请先保存应用凭证。"}
			}
			if err := p.client.Check(ctx); err != nil {
				return 502, response{"message": "无法获取钉钉应用令牌，请检查凭证与网络。"}
			}
			return 200, ok
		case "verify":
			var input struct{ HMACSecret string }
			if json.Unmarshal(r.Body, &input) != nil || !secretPattern.MatchString(p.secret) || !hmac.Equal([]byte(input.HMACSecret), []byte(p.secret)) {
				return 400, response{"message": "HMAC 密钥与已保存的配置不符。"}
			}
		case "records", "retry", "confirm":
		default:
			return 404, response{"message": "接口不存在。"}
		}
	}
	if err := p.ready(); err != nil {
		return 400, response{"message": err.Error()}
	}
	var batch []delivery.Event
	if path == "alerts" {
		var err error
		// Redelivering a signed body must not change its displayed duration.
		ts, _ := strconv.ParseInt(r.GetHTTPHeader("X-Alert-Timestamp"), 10, 64)
		batch, err = p.cfg.events(r.Body, org, time.Unix(ts, 0))
		if err != nil {
			return 400, response{"message": err.Error()}
		}
	}
	unavailable := response{"message": "通知队列不可用，请检查插件数据目录权限与剩余空间。"}
	if err := p.start(org); err != nil {
		return 503, unavailable
	}
	switch path {
	case "alerts":
		if err := p.store.Enqueue(ctx, batch); err != nil {
			return 503, unavailable
		}
		p.signal()
		return 202, response{"accepted": len(batch)}
	case "records":
		records, err := p.store.List(ctx, 200)
		if err != nil {
			return 503, unavailable
		}
		local := now.In(zone)
		day := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, zone)
		count, err := p.store.CountCreatedSince(ctx, day)
		if err != nil {
			return 503, unavailable
		}
		return 200, response{"records": records, "createdToday": count}
	case "retry", "confirm":
		var input struct {
			ID        string
			Confirmed bool
		}
		if json.Unmarshal(r.Body, &input) != nil || input.ID == "" {
			return 400, response{"message": "缺少通知 ID。"}
		}
		var err error
		if path == "confirm" {
			if !input.Confirmed {
				return 400, response{"message": "请先在目标群中确认原卡片已投放。"}
			}
			err = p.store.Confirm(ctx, input.ID)
		} else {
			err = p.store.Retry(ctx, input.ID)
		}
		switch {
		case errors.Is(err, delivery.ErrNotFound):
			return 404, response{"message": "通知不存在。"}
		case errors.Is(err, delivery.ErrNotFailed):
			return 409, response{"message": "该通知当前不支持此操作，请刷新记录。"}
		case err != nil:
			return 503, unavailable
		}
		p.signal()
	}
	return 200, ok
}
