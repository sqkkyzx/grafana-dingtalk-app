package plugin

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/sqkkyzx/grafana-dingtalk-app/internal/delivery"
)

const (
	ID      = "sqkkyzx-dingtalk-app"
	maxBody = 4 << 20
	layout  = "2006-01-02 15:04:05"
)

var (
	zone          = time.FixedZone("UTC+8", 8*3600)
	channelID     = regexp.MustCompile("^[a-z0-9][a-z0-9-]{0,39}$")
	secretPattern = regexp.MustCompile("^[ -~]{32,}$")
	fieldNames    = strings.Fields("title status statusText color device summary description startsAt endsAt duration reason note dashboardURL generatorURL severity")
)

type channel struct {
	ID         string
	Name       string
	GroupID    string
	TemplateID string
	FieldMap   map[string]string
}

type settings struct {
	ClientID      string
	Channels      []channel
	RetentionDays int
	RepeatMode    string
}

func (c settings) validate() error {
	if strings.TrimSpace(c.ClientID) == "" || len(c.Channels) == 0 {
		return errors.New("请先配置机器人和通知渠道。")
	}
	if c.RetentionDays < 1 || c.RetentionDays > 365 || (c.RepeatMode != "update" && c.RepeatMode != "ignore") {
		return errors.New("记录保留天数或重复通知策略无效。")
	}
	ids, names := map[string]bool{}, map[string]bool{}
	for _, ch := range c.Channels {
		if !channelID.MatchString(ch.ID) || strings.TrimSpace(ch.Name) == "" || strings.TrimSpace(ch.TemplateID) == "" || strings.TrimSpace(ch.GroupID) == "" ||
			ids[ch.ID] || names[ch.Name] {
			return errors.New("请核对渠道 ID、联系点名称、群会话和模板配置。")
		}
		ids[ch.ID], names[ch.Name] = true, true
		targets := make(map[string]bool)
		known := 0
		for _, src := range fieldNames {
			key, mapped := ch.FieldMap[src]
			if mapped {
				known++
			} else {
				key = src
			}
			if strings.TrimSpace(key) == "" || len(key) > 100 || targets[key] {
				return errors.New("模板变量名必须唯一且长度在 1 到 100 字节之间。")
			}
			targets[key] = true
		}
		if known != len(ch.FieldMap) {
			return errors.New("未知的模板来源字段。")
		}
	}
	return nil
}

// Grafana signs the exact bytes on the wire, prefixed with a Unix timestamp.
func authenticate(headers http.Header, raw []byte, secret string, now time.Time) bool {
	timestamps := headers.Values("X-Alert-Timestamp")
	signatures := headers.Values("X-Alert-Signature")
	if !secretPattern.MatchString(secret) || len(timestamps) != 1 || len(signatures) != 1 {
		return false
	}
	ts, err := strconv.ParseInt(timestamps[0], 10, 64)
	if err != nil || ts < now.Unix()-300 || ts > now.Unix()+300 {
		return false
	}
	got, err := hex.DecodeString(signatures[0])
	if err != nil || len(got) != sha256.Size {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(timestamps[0] + ":"))
	mac.Write(raw)
	return hmac.Equal(got, mac.Sum(nil))
}

type alert struct {
	Status       string
	Fingerprint  string
	StartsAt     time.Time
	EndsAt       time.Time
	Labels       map[string]string
	Annotations  map[string]string
	DashboardURL string
	GeneratorURL string
}

type webhook struct {
	Receiver        string
	OrgID           int64
	TruncatedAlerts int
	Alerts          []alert
}

func (c settings) events(raw []byte, org int64, now time.Time) ([]delivery.Event, error) {
	var w webhook
	if err := json.Unmarshal(raw, &w); err != nil || w.OrgID != org || org <= 0 || len(w.Alerts) == 0 || w.TruncatedAlerts != 0 {
		return nil, errors.New("请使用当前组织的完整 Grafana Webhook 消息，Max Alerts 设为 0。")
	}
	var target channel
	for _, ch := range c.Channels {
		if ch.Name == w.Receiver {
			target = ch
			break
		}
	}
	if target.ID == "" {
		return nil, errors.New("联系点名称与已配置的通知渠道不匹配。")
	}
	batch := make([]delivery.Event, 0, len(w.Alerts))
	for _, a := range w.Alerts {
		if a.StartsAt.IsZero() || strings.TrimSpace(a.Fingerprint) == "" ||
			(a.Status != "firing" && a.Status != "resolved") || (a.Status == "resolved" && a.EndsAt.Before(a.StartsAt)) {
			return nil, errors.New("告警缺少有效的指纹、状态或起止时间。")
		}
		// Fingerprints repeat across incidents. Use the canonical start instant,
		// not a group status, route name or delivery time, to identify one run.
		key, _ := json.Marshal([]any{ID, org, c.ClientID, target.ID, target.GroupID, a.Fingerprint, a.StartsAt.UTC().Format(time.RFC3339Nano)})
		digest := sha256.Sum256(key)
		fields := a.render(now)
		mapped := make(map[string]string, len(fields))
		for k, v := range fields {
			if alias := target.FieldMap[k]; alias != "" {
				k = alias
			}
			mapped[k] = clip(v)
		}
		batch = append(batch, delivery.Event{
			ID: hex.EncodeToString(digest[:]), Channel: target.ID, ClientID: c.ClientID, GroupID: target.GroupID, TemplateID: target.TemplateID,
			Title: clip(fields["title"]), Status: a.Status, Fields: mapped, IgnoreRepeat: c.RepeatMode == "ignore",
		})
	}
	return batch, nil
}

func clip(s string) string {
	if len(s) <= 1024 {
		return s
	}
	n := 1024 - len("…")
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…"
}

func first(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func safeLink(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") || len(raw) > 1024 {
		return ""
	}
	return u.String()
}

func (a alert) render(now time.Time) map[string]string {
	l, n := a.Labels, a.Annotations
	reason := n["grafana_state_reason"]
	end, text, color, until := "", "告警中", "red", now
	note := ""
	if a.Status == "resolved" {
		until = a.EndsAt
		end, text, color = until.In(zone).Format(layout), "告警已解除", "green"
		note = n["resolution_note"]
		if reason != "" {
			text, color = "已解除·请核实", "orange"
			note = first(note, "请核实监测数据和规则状态。")
		}
	}
	seconds := int64(max(0, until.Sub(a.StartsAt)/time.Second))
	duration := fmt.Sprintf("%02d:%02d:%02d", seconds/3600, seconds/60%60, seconds%60)
	return map[string]string{
		"title": first(l["alertname"], "Grafana 告警"), "status": a.Status, "statusText": text, "color": color,
		"device": first(l["device_name"], l["instance"], l["host"]), "summary": n["summary"], "description": n["description"],
		"startsAt": a.StartsAt.In(zone).Format(layout), "endsAt": end, "duration": duration,
		"reason": reason, "note": note, "dashboardURL": safeLink(first(n["dashboard_link"], a.DashboardURL)),
		"generatorURL": safeLink(a.GeneratorURL), "severity": l["severity"],
	}
}
