# 钉钉互动卡片模板

同一张消息卡片展示告警触发和恢复。Grafana 插件在首次触发时投放卡片，收到恢复通知后更新该卡片的变量。

## 准备企业内部应用与群机器人

1. 在钉钉开发者后台创建企业内部应用。在「应用能力」中开启「机器人」，填写机器人信息，保存并发布应用。插件将此应用的 Client ID（AppKey）用作普通群里的应用机器人编码。 [创建企业内部应用机器人](https://open.dingtalk.com/document/orgapp/the-creation-and-installation-of-the-application-robot-in-the)
2. 在应用的「权限管理」中申请并确认 **互动卡片实例写权限** 已生效。创建并投放卡片和更新卡片都使用此权限。 [创建并投放卡片](https://open.dingtalk.com/document/orgapp/create-and-deliver-cards) · [更新卡片](https://open.dingtalk.com/document/orgapp/interactive-card-update-interface)
3. 在目标群的机器人设置中添加这个应用机器人。取得目标群的 `openConversationId`，例如由企业内部应用调用 `chooseChat` 选择群聊后读取返回值。Grafana 渠道的「群会话 ID」填完整的 `cid…` 原值，保留末尾的等号。群号、`chatId`、邀请链接和带 `dtv1.card//` 前缀的场域 ID 不适用于此输入框。 [互动卡片快速入门](https://open.dingtalk.com/document/orgapp/quick-start-2) · [选择会话 chooseChat](https://open.dingtalk.com/document/orgapp/jsapi-choose-chat)

## 搭建与发布模板

1. 在钉钉卡片平台点击「新建模板」，选择 **消息卡片**。如果选择关联应用，请选上一步配置的企业内部应用。创建后点「编辑」打开搭建器。 [卡片平台](https://open-dev.dingtalk.com/fe/card) · [模板搭建与发布](https://open.dingtalk.com/document/orgapp/card-template-building-and-publishing)
2. 在左侧「数据源」中新增卡片要用的普通变量，类型选字符串，使用公有数据。变量名区分大小写。可直接使用下表的默认变量名，也可在 Grafana 的对应渠道填写字段映射，将来源字段映射到模板里的变量名。 [卡片模板搭建器](https://open.dingtalk.com/document/orgapp/overview-card-template)
3. 在组件属性里绑定变量。标题绑定 `title`，状态栏绑定 `statusText`，文本区绑定 `device`、`summary`、`description` 和时间字段。可把跳转按钮的链接绑定到 `dashboardURL` 或 `generatorURL`。空字段可配合组件的显示条件隐藏。 `color` 的值是状态名称，可用模板的样式规则将它映射成对应颜色，状态仍应显示文字。 [卡片模板搭建器](https://open.dingtalk.com/document/orgapp/overview-card-template)
4. 打开「数据源」→「Mock」，选公有数据，把下面的两份 JSON 依次粘贴到编辑区，检查触发与恢复的预览。若模板只声明了部分变量，可在模拟数据中保留对应字段。 [数据源面板和 Mock 数据](https://open.dingtalk.com/document/orgapp/data-source-panel)
5. 点击「发布」，复制模板的完整 ID。在 Grafana 应用配置中填入该渠道的「模板 ID」，填写群会话 ID 并保存。使用字段映射时，Mock JSON 的键也要替换成对应的模板变量名。 [模板搭建与发布](https://open.dingtalk.com/document/orgapp/card-template-building-and-publishing)

## 模板变量

| 默认变量名 | 含义和来源 |
| --- | --- |
| `title` | 告警名称，优先用标签 `alertname` |
| `status` | `firing` 为告警中，`resolved` 为已解除 |
| `statusText` | 告警中、告警已解除，或已解除·请核实 |
| `color` | `red` 告警中、`green` 已解除、`orange` 已解除且需要核实 |
| `device` | 依次取标签 `device_name`、`instance`、`host` 中第一个有值的字段 |
| `summary`、`description` | 同名告警注解 |
| `startsAt`、`endsAt` | 触发时间和结束时间，均为 UTC+8，触发时结束时间为空 |
| `duration` | 持续时长，格式为 `HH:mm:ss`，小时可超过 24 |
| `reason` | 告警注解 `grafana_state_reason` |
| `note` | 恢复时的 `resolution_note` 注解，带状态原因且无注解时显示核实提示 |
| `dashboardURL` | 优先取告警注解 `dashboard_link`，其次取 Grafana 的 `dashboardURL` |
| `generatorURL` | Grafana 的告警规则链接 |
| `severity` | 告警标签 `severity` |

变量值都是字符串，可选数据缺失时为空字符串。模板变量名最多 100 字节，字段值最多 1024 字节。 [API 卡片数据的填写说明](https://open.dingtalk.com/document/orgapp/instructions-for-filling-in-api-card-data)

## 告警触发模拟数据

```json
{
  "title": "设备心跳告警",
  "status": "firing",
  "statusText": "告警中",
  "color": "red",
  "device": "device-01",
  "summary": "采集器停止上报",
  "description": "过去 5 分钟未收到设备心跳。",
  "startsAt": "2026-01-01 08:00:00",
  "endsAt": "",
  "duration": "00:05:00",
  "reason": "",
  "note": "",
  "dashboardURL": "https://example.com/d/device-health",
  "generatorURL": "https://example.com/alerting/grafana/device-heartbeat/view",
  "severity": "warning"
}
```

## 告警恢复模拟数据

```json
{
  "title": "设备心跳告警",
  "status": "resolved",
  "statusText": "告警已解除",
  "color": "green",
  "device": "device-01",
  "summary": "采集器停止上报",
  "description": "过去 5 分钟未收到设备心跳。",
  "startsAt": "2026-01-01 08:00:00",
  "endsAt": "2026-01-01 08:12:32",
  "duration": "00:12:32",
  "reason": "",
  "note": "采集已恢复。",
  "dashboardURL": "https://example.com/d/device-health",
  "generatorURL": "https://example.com/alerting/grafana/device-heartbeat/view",
  "severity": "warning"
}
```

## 常见错误

| 现象 | 核对内容 |
| --- | --- |
| 「检查连通性」失败、`invalidClientIdOrSecret` 或 `InvalidAuthentication` | 核对 Grafana 保存的 Client ID、Client Secret 和服务端到钉钉开放平台的网络。连通性检查仅验证能否取得应用访问令牌。 |
| HTTP 403 或提示接口权限不足 | 核对应用是否已获准使用「互动卡片实例写权限」，以及应用版本和权限是否已生效。 |
| `param.templateNotExist` 或 `param.templateUnpublished` | 核对应用所在组织、模板发布状态和填写的完整模板 ID。 |
| 提示投放未确认、HTTP 200 但群里未见消息 | 核对机器人是否已添加到目标群，以及渠道使用的是该群的 `openConversationId`。钉钉的群投放结果独立于外层 HTTP 状态。 |
| `param.cardAlreadyExist` | 钉钉已找到该告警的卡片实例。请检查目标群是否存在对应消息，实例存在本身无法确认已投放。 |
| 告警卡片字段为空或显示成占位文本 | 检查组件绑定的变量名、变量是否为字符串、数据是否来自公有变量，以及 Grafana 渠道字段映射。 |
| 已触发但卡片未更新为恢复 | 确认联系点允许发送恢复通知，再核对 Grafana 插件的投递记录。 |

接口错误码和响应字段可查阅 [应用访问令牌](https://open.dingtalk.com/document/orgapp/obtain-the-access_token-of-an-internal-app)、[创建并投放卡片](https://open.dingtalk.com/document/orgapp/create-and-deliver-cards) 和 [更新卡片](https://open.dingtalk.com/document/orgapp/interactive-card-update-interface)。
