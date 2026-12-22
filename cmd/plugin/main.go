package main

import (
	"github.com/grafana/grafana-plugin-sdk-go/backend"
	"github.com/grafana/grafana-plugin-sdk-go/backend/app"
	"github.com/sqkkyzx/grafana-dingtalk-app/internal/dingtalk"
	"github.com/sqkkyzx/grafana-dingtalk-app/internal/plugin"
	"os"
)

func main() {
	if err := app.Manage(plugin.ID, plugin.Factory(func(id, secret string) plugin.CardClient {
		return dingtalk.New(id, secret)
	}), app.ManageOpts{}); err != nil {
		backend.Logger.Error("Unable to serve DingTalk app", "error", err)
		os.Exit(1)
	}
}
