package plugin

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

var testSecret = strings.Repeat("s", 32)

func signed(raw []byte, now time.Time) http.Header {
	ts := strconv.FormatInt(now.Unix(), 10)
	mac := hmac.New(sha256.New, []byte(testSecret))
	mac.Write([]byte(ts + ":"))
	mac.Write(raw)
	h := http.Header{}
	h.Set("X-Alert-Timestamp", ts)
	h.Set("X-Alert-Signature", hex.EncodeToString(mac.Sum(nil)))
	return h
}

func TestSignature(t *testing.T) {
	now := time.Now()
	raw := []byte("signed body")
	h := signed(raw, now)
	if !authenticate(h, raw, testSecret, now) {
		t.Fatal("valid signature refused")
	}
	if authenticate(h, []byte("signed body "), testSecret, now) || authenticate(h, raw, "", now) ||
		authenticate(h, raw, testSecret, now.Add(301*time.Second)) || authenticate(h, raw, testSecret, now.Add(-301*time.Second)) {
		t.Fatal("accepted a modified body, missing secret or expired timestamp")
	}
	h.Add("X-Alert-Signature", h.Get("X-Alert-Signature"))
	if authenticate(h, raw, testSecret, now) {
		t.Fatal("ambiguous header accepted")
	}
}

func config() settings {
	return settings{ClientID: "test-app", RetentionDays: 30, RepeatMode: "update", Channels: []channel{
		{ID: "ops", Name: "Operations", GroupID: "cidExample", TemplateID: "demo", FieldMap: map[string]string{"device": "hostName"}},
	}}
}

func TestMixedGroupAndRender(t *testing.T) {
	raw := []byte(`{"receiver":"Operations","orgId":1,"status":"firing","alerts":[
        {"status":"firing","fingerprint":"abc","startsAt":"2026-01-20T00:01:00Z",
        "labels":{"device_name":"Switch","instance":"ip","alertname":"Ping"},
        "annotations":{"dashboard_link":"javascript:invalid","summary":"Timeout"}},
        {"status":"resolved","fingerprint":"def","startsAt":"2026-01-20T00:00:00Z",
         "endsAt":"2026-01-21T01:00:03Z","annotations":{"grafana_state_reason":"MissingSeries","resolution_note":"Check data"}}
    ]}`)
	cfg := config()
	if err := cfg.validate(); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 1, 20, 0, 2, 0, 0, time.UTC)
	batch, err := cfg.events(raw, 1, now)
	if err != nil || len(batch) != 2 {
		t.Fatalf("wanted 2 events: %v", err)
	}
	a, b := batch[0], batch[1]
	if a.Title != "Ping" || a.Fields["hostName"] != "Switch" || a.Fields["duration"] != "00:01:00" || a.Fields["dashboardURL"] != "" ||
		a.Fields["startsAt"] != "2026-01-20 08:01:00" || a.Fields["status"] != "firing" || a.Fields["color"] != "red" {
		t.Fatalf("firing fields: %+v", a.Fields)
	}
	if b.Status != "resolved" || b.Fields["duration"] != "25:00:03" || b.Fields["color"] != "orange" ||
		b.Fields["note"] != "Check data" || b.Fields["endsAt"] != "2026-01-21 09:00:03" {
		t.Fatalf("resolved fields: %+v", b.Fields)
	}
	if _, err := cfg.events(raw, 2, now); err == nil {
		t.Fatal("cross-org batch accepted")
	}
	if _, err := cfg.events([]byte(strings.Replace(string(raw), "Operations", "unknown", 1)), 1, now); err == nil {
		t.Fatal("unknown route")
	}
	if _, err := cfg.events([]byte(strings.Replace(string(raw), `"orgId":1`, `"orgId":1,"truncatedAlerts":1`, 1)), 1, now); err == nil {
		t.Fatal("partial batch")
	}
	if _, err := cfg.events([]byte(strings.Replace(string(raw), "def", "", 1)), 1, now); err == nil {
		t.Fatal("one invalid alert should reject batch")
	}
}

func TestIncidentKey(t *testing.T) {
	now := time.Now().UTC()
	w := webhook{Receiver: "Operations", OrgID: 1, Alerts: []alert{{Status: "firing", Fingerprint: "sensor", StartsAt: now}}}
	cfg := config()
	key := func() string {
		body, _ := json.Marshal(w)
		events, err := cfg.events(body, w.OrgID, now)
		if err != nil {
			t.Fatal(err)
		}
		return events[0].ID
	}
	id := key()
	w.Alerts[0].Status = "resolved"
	w.Alerts[0].StartsAt = now.In(zone)
	w.Alerts[0].EndsAt = now.Add(time.Minute)
	if key() != id {
		t.Fatal("offset or state changed incident ID")
	}
	w.Alerts[0].StartsAt = now.Add(time.Second)
	if key() == id {
		t.Fatal("new incident was merged")
	}
	w.Alerts[0].StartsAt = now
	w.OrgID = 2
	if key() == id {
		t.Fatal("organization collision")
	}
	w.OrgID = 1
	cfg.Channels[0].GroupID = "other"
	if key() == id {
		t.Fatal("group collision")
	}
}

func TestSettingsAndFields(t *testing.T) {
	cfg := config()
	cfg.Channels[0].FieldMap["title"] = "status"
	if cfg.validate() == nil {
		t.Fatal("mapping collided with default key")
	}
	cfg = config()
	cfg.Channels = append(cfg.Channels, cfg.Channels[0])
	if cfg.validate() == nil {
		t.Fatal("duplicate channel")
	}
	for _, start := range []string{"", "a", "ab"} {
		result := clip(start + strings.Repeat("字", 512))
		if len(result) > 1024 || !utf8.ValidString(result) || !strings.HasSuffix(result, "…") {
			t.Fatal("invalid UTF-8 clipping")
		}
	}
	for _, s := range []string{"http://user:secret@example.com", "javascript:void(0)", "//example.org", "data:application/html,"} {
		if safeLink(s) != "" {
			t.Fatal("unsafe card link")
		}
	}
}
