package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/grafana/grafana-plugin-sdk-go/backend"
	"github.com/sqkkyzx/grafana-dingtalk-app/internal/delivery"
	"github.com/sqkkyzx/grafana-dingtalk-app/internal/dingtalk"
)

type sent struct {
	create     bool
	id, status string
}
type fake struct {
	ch  chan sent
	err error
}

func (f *fake) Check(context.Context) error { return f.err }
func (f *fake) Send(_ context.Context, create bool, _, _, id string, fields map[string]string) error {
	f.ch <- sent{create, id, fields["status"]}
	return f.err
}

func newTestApp(t *testing.T, f *fake) *instance {
	t.Helper()
	t.Setenv("GF_PLUGIN_DATA_DIR", t.TempDir())
	data, _ := json.Marshal(config())
	result, err := Factory(func(string, string) CardClient { return f })(t.Context(), backend.AppInstanceSettings{
		JSONData: data, DecryptedSecureJSONData: map[string]string{"clientSecret": "only-for-unit-tests", "hmacSecret": testSecret},
	})
	if err != nil {
		t.Fatal(err)
	}
	p := result.(*instance)
	t.Cleanup(p.Dispose)
	return p
}

func call(p *instance, role, path, method, body string) (int, response) {
	r := &backend.CallResourceRequest{PluginContext: backend.PluginContext{OrgID: 1, User: &backend.User{Role: role}},
		Method: method, Path: path, Body: []byte(body), Headers: signed([]byte(body), time.Now())}
	return p.route(context.Background(), r)
}

func TestRoleChecks(t *testing.T) {
	p := newTestApp(t, &fake{err: errors.New("sensitive error")})
	for _, path := range []string{"pause", "resume", "confirm", "retry", "verify", "check", "records"} {
		method := "POST"
		if path == "records" {
			method = "GET"
		}
		for _, role := range []string{"Viewer", "Editor", "None", ""} {
			code, _ := call(p, role, path, method, "{}")
			if code != 403 {
				t.Fatalf("%s could use %s", role, path)
			}
		}
	}
	if code, msg := call(p, "Admin", "check", "POST", "{}"); code != 502 || strings.Contains(msg["message"].(string), "sensitive") {
		t.Fatal("unsafe connection error")
	}
	for _, role := range []string{"Admin", "Editor"} {
		if code, _ := call(p, role, "alerts", "POST", "{}"); code != 403 {
			t.Fatal("elevated contact credential accepted")
		}
	}
	if code, _ := call(p, "Viewer", "alerts", "POST", "{}"); code != 400 {
		t.Fatal("invalid payload accepted")
	}
	if p.store != nil {
		t.Fatal("unauthorized or invalid messages started the queue")
	}
}

func TestDeliveryWithLostReceipt(t *testing.T) {
	f := &fake{make(chan sent, 3), dingtalk.ErrCardAlreadyExists}
	p := newTestApp(t, f)
	const payload = `{"receiver":"Operations","orgId":1,"alerts":[{"fingerprint":"a","status":"firing","startsAt":"2026-01-01T00:00:00Z","endsAt":"2026-01-01T00:12:00Z"}]}`
	run := func(role, path, body string, want int) {
		t.Helper()
		if code, msg := call(p, role, path, "POST", body); code != want {
			t.Fatalf("%s got %d, %v", path, code, msg)
		}
	}
	run("Viewer", "alerts", payload, 202)
	var first sent
	select {
	case first = <-f.ch:
	case <-time.After(3 * time.Second):
		t.Fatal("worker did not run")
	}
	if !first.create {
		t.Fatal("first operation not a create")
	}
	for until := time.Now().Add(3 * time.Second); ; {
		records, err := p.store.List(t.Context(), 1)
		if err != nil {
			t.Fatal(err)
		}
		if len(records) == 1 && records[0].CanConfirm {
			break
		}
		if time.Now().After(until) {
			t.Fatal("lost receipt not marked")
		}
		time.Sleep(10 * time.Millisecond)
	}
	run("Viewer", "alerts", strings.Replace(payload, "firing", "resolved", 1), 202)
	run("Admin", "pause", "{}", 200)
	run("Viewer", "alerts", payload, 503)
	f.err = nil
	run("Admin", "resume", "{}", 200)
	input := `{"id":"` + first.id + `"}`
	run("Admin", "confirm", input, 400)
	input = strings.Replace(input, "}", `,"confirmed":true}`, 1)
	run("Admin", "confirm", input, 200)
	select {
	case next := <-f.ch:
		if next.create || next.id != first.id || next.status != "resolved" {
			t.Fatal("failed to update original card", next)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no update")
	}
	run("Admin", "confirm", input, 409)
}

func TestOldTargetRejected(t *testing.T) {
	p := newTestApp(t, &fake{})
	if p.send(t.Context(), true, delivery.Event{Channel: "ops", ClientID: "test-app", GroupID: "removed", TemplateID: "demo"}) != delivery.ErrTargetChanged {
		t.Fatal("obsolete channel used")
	}
}
