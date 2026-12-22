# Grafana 钉钉告警 App

Grafana 首次触发告警时，应用机器人向钉钉群投放一张互动卡片。收到 `resolved` 时，插件在原消息上更新状态、解除时间和持续时长。同一设备再次触发会生成新卡片。

这个项目面向自托管、单实例 Grafana 13.4，插件 ID 为 `sqkkyzx-dingtalk-app`。Grafana 管理 Go 后端进程和 React 界面。联系点使用 Grafana 自带的 Webhook 类型，不需要另外部署代理服务或开放端口。

| 收到的事件 | 群内行为 |
| --- | --- |
| 首次触发 | 通过企业内部应用机器人创建互动卡片 |
| 重复触发 | 更新同一卡片，或按应用设置忽略 |
| 告警解除 | 原卡更新为「告警已解除」 |
| 有 `grafana_state_reason` 的解除 | 原卡标记「已解除·请核实」，显示原因，避免把数据缺失当成设备恢复 |
| 晚到的触发、重复解除 | 不重新打开已结束的那轮告警 |
| 只收到解除，未跟踪到首次投放 | 记录为已跳过，不补发新消息 |

既往由普通群机器人发出的 Markdown、ActionCard 消息不能转换为互动卡片。切换渠道时，应让旧联系点负责的未结告警先结束。原地更新不会额外发送一条恢复提醒。

## 安装

1. 下载 [Actions 构建产物](https://github.com/sqkkyzx/grafana-dingtalk-app/actions/workflows/ci.yml)，解开外层归档，按 Grafana 所在系统选择对应的插件 ZIP。也可以按下方步骤从源码构建。用同目录的 `SHA256SUMS` 校验安装包。
2. 把选中的插件 ZIP 解压到 Grafana 的插件目录，保留顶层文件夹和后端可执行权限。默认容器路径应为 `/var/lib/grafana/plugins/sqkkyzx-dingtalk-app/plugin.json`。
3. 为插件准备可写、持久化的本地目录。默认使用 `/var/lib/grafana/sqkkyzx-dingtalk-app`，与插件安装目录分开。若需更改可在 Grafana 配置中指定绝对路径。

```ini
[plugin.sqkkyzx-dingtalk-app]
data_dir = /var/lib/grafana/sqkkyzx-dingtalk-app
```

4. 自行构建和 CI 提供的包均未签名。生产建议按 [Grafana 官方签名流程](https://grafana.com/developers/plugin-tools/publish-a-plugin/sign-a-plugin)对自己使用的插件目录签名。私有签名需要与插件 ID 匹配的 Grafana Cloud 组织和实际站点的 `root_url`，私有签名包不能公开分发。隔离测试环境可在 `[plugins]` 的 `allow_loading_unsigned_plugins` 列表中仅追加 `sqkkyzx-dingtalk-app`，保留已有条目。请先审查来源和校验值。
5. 重启 Grafana，在「管理 → 插件和数据 → 插件」中找到「钉钉告警」，进入「应用配置」。首次安装若尚未启用，使用 Grafana 的启用按钮，或在应用配置中填完必要字段后启用。

## 配置与验证

### 钉钉侧

按 [钉钉模板配置指引](docs/dingtalk.md) 发布企业内部应用机器人、申请 `Card.Instance.Write` 权限、将机器人加入测试群并发布消息卡片模板。准备应用 Client ID、Client Secret、群 `openConversationId` 和模板 ID。

### Grafana 侧

1. 组织管理员在「应用配置」填入应用凭据。生成 Webhook HMAC 密钥，先将密钥保存在安全的凭据管理器中，保存后页面不会回显。该组织所有渠道共用这一密钥，轮换时需要同步更新联系点。
2. 添加群渠道，填写稳定的渠道 ID、唯一的联系点名称、群会话 ID、模板 ID。字段映射留空时使用默认变量名。可以切换三种示意状态检查字段和 JSON。选择重复告警策略、记录保留天数并保存。
3. 在「通知管理」点击「检查连通性」验证钉钉应用令牌。它不会发卡，也不能证明群和模板权限有效。
4. 为 Webhook 在当前组织创建专用服务账号。具备细粒度 RBAC 时，优先使用 None 角色并授予 `plugins.app:access`，作用域限定为 `plugins:id:sqkkyzx-dingtalk-app`。其他情况下可用专用 Viewer，先核对其可能拥有的其他数据访问权限。插件入口拒绝 Admin 和 Editor。令牌仅放在联系点的认证凭据中。
5. 点击「创建联系点」，选择渠道、入口，填入专用令牌和同一 HMAC 密钥。当前 HTTPS 站点必须从 Grafana 服务端可达。只有确认同一容器的 `127.0.0.1:3000` 和子路径指向本 Grafana 时才选本机方式。向导校验当前组织的身份及密钥，只新建联系点，不改规则、通知策略或同名联系点。
6. 用一条隔离的测试规则触发、重复触发、解除，再次触发。验证第一次只出现一张卡，解除时原卡内容发生变化，下一轮生成新卡。最后再把需要的规则指向该联系点。Grafana 的「测试」按钮可能使用临时的 receiver 名称或不同的事件时间，无法覆盖同一轮告警的完整验证。

手动配置时使用下表。完整的 [默认 Webhook JSON](https://grafana.com/docs/grafana/latest/alerting/configure-notifications/manage-contact-points/integrations/webhook-notifier/) 会保留每个告警实例的指纹、状态和时间。

| 联系点选项 | 值 |
| --- | --- |
| 名称 | 精确匹配应用中的联系点名称 |
| 类型、方法 | Webhook，POST |
| URL | Grafana 根地址加 `/api/plugins/sqkkyzx-dingtalk-app/resources/alerts` |
| Authorization | Bearer，使用专用服务账号令牌 |
| HMAC Secret | 已保存在插件中的密钥，至少 32 个可打印 ASCII 字符 |
| Header | `X-Alert-Signature` |
| Timestamp Header | `X-Alert-Timestamp` |
| Max Alerts | 0 |
| Disable resolved message | 关闭 |
| Custom Payload | 留空 |

## 可靠性与运维

- 接口按原始请求体验签，只接受前后 5 分钟内的时间戳。整批写入本地 SQLite 事务后返回 HTTP 202。Grafana 显示 Webhook 成功只代表插件已接收。请查看通知记录中的实际投递状态。
- 插件逐项处理 `alerts[]`。组织、应用、渠道 ID、群、指纹和规范化的 `startsAt` 共同决定卡片 `outTrackId`。更换渠道、群或应用会影响存量告警的关联，应在告警结束后变更。插件不会把旧的待发送内容转投新群。
- 临时失败最多自动尝试 5 次，退避间隔为 5、10、20、40 秒。卡片已存在、卡片缺失、目标变更等情况等待人工核对。若钉钉已经投放但回执丢失，管理员核实目标群原卡后，可选择「已在群中找到原卡」，将最新状态以更新请求写回。无法确认时不要使用此操作。
- Grafana 按请求初始化组织实例。重启后，第一条有效 Webhook、获取通知记录或已认证的插件健康检查会恢复该组织的队列。若要求无新告警时也立即恢复待发任务，配置现有监控定期访问 `GET /api/plugins/sqkkyzx-dingtalk-app/health`，使用相应组织的专用服务账号。健康检查会唤醒存量任务。
- 变更或禁用请从本应用的「应用配置」保存，页面会先暂停旧队列。直接从 Grafana 通用开关、配置文件或 API 禁用时，旧实例可能仍会处理存量任务直到被回收。紧急停发应同时停止路由并撤销相关凭据。
- 记录页展示最近 200 个事件，今日新增按 UTC+8 计算。每小时只清理超过保留期且已解除并投递完成或跳过的事件。未解除、重试中和失败记录会保留。SQLite 包含告警内容、群标识和链接，需限制目录权限并妥善备份。数据库按组织隔离，使用 WAL，暂不支持跨副本共享队列。
- Client Secret 和签名密钥使用 Grafana `secureJsonData` 保存。渠道名称、群标识和模板 ID 属于普通配置。请勿把密钥放入普通字段、告警标签、注解或链接。

## 开发与测试

使用 Go 1.27.3 或更新版本、Node.js 24 和 Python 3.10+。构建和单元测试不需要钉钉凭据。

```sh
npm ci
npm run typecheck
npm test
go mod verify
go vet ./internal/... ./cmd/...
go test -race ./internal/... ./cmd/...
python3 scripts/package.py
```

默认在 `artifacts/` 生成 Linux amd64 和 arm64 归档。也可以指定目标，例如 `python3 scripts/package.py darwin-arm64`。安装包通过白名单打包，不复制测试程序、配置文件或数据库。

隔离联调需要本机已解压的 Grafana 13.4.0。执行下方命令会临时启动仅监听本机随机端口的 Grafana，在该临时实例中创建测试账号、联系点和规则，并验证重启、乱序事件以及真实告警评估的触发和解除。测试专用二进制在 HTTP 传输层模拟钉钉，结束后删除临时数据。

```sh
python3 scripts/smoke.py /path/to/extracted-grafana
```

项目尚未通过钉钉真实群联调和 Grafana 插件目录审核。
