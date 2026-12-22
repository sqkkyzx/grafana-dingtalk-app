//go:build smoke

// This test executable replaces the outbound HTTP transport, keeping the real
// plugin RPC, webhook handling, persistence, token and card serialization code.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/grafana/grafana-plugin-sdk-go/backend/app"
	"github.com/sqkkyzx/grafana-dingtalk-app/internal/dingtalk"
	"github.com/sqkkyzx/grafana-dingtalk-app/internal/plugin"
)

type localTransport struct{}

func (localTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Host != "api.dingtalk.com" {
		return nil, fmt.Errorf("unexpected destination")
	}
	defer r.Body.Close()
	var req struct {
		OutTrackID  string
		OpenSpaceID string
		CardData    struct{ CardParamMap map[string]string }
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		return nil, err
	}
	var body any
	switch r.Method + " " + r.URL.Path {
	case "POST /v1.0/oauth2/accessToken":
		body = map[string]any{"accessToken": "offline", "expireIn": 7200}
	case "POST /v1.0/card/instances/createAndDeliver":
		if !strings.EqualFold(req.OpenSpaceID, "dtv1.card//IM_GROUP.cidSmoke") {
			return nil, fmt.Errorf("unexpected group")
		}
		body = map[string]any{"success": true, "result": map[string]any{"outTrackId": req.OutTrackID, "deliverResults": []map[string]any{{"spaceType": "IM_GROUP", "spaceId": "cidSmoke", "success": true}}}}
	case "PUT /v1.0/card/instances":
		body = map[string]any{"success": true, "result": true}
	default:
		return nil, fmt.Errorf("unexpected operation")
	}
	if req.OutTrackID != "" {
		f, err := os.OpenFile(filepath.Join(os.Getenv("GF_PLUGIN_DATA_DIR"), "calls.jsonl"), os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0600)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		if err := json.NewEncoder(f).Encode([]string{r.Method, req.OutTrackID, req.CardData.CardParamMap["status"]}); err != nil {
			return nil, err
		}
	}
	data, _ := json.Marshal(body)
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(data))), Header: make(http.Header), Request: r}, nil
}

func main() {
	http.DefaultTransport = localTransport{}
	if err := app.Manage(plugin.ID, plugin.Factory(func(id, secret string) plugin.CardClient { return dingtalk.New(id, secret) }), app.ManageOpts{}); err != nil {
		panic(err)
	}
}
