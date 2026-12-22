export const PLUGIN_ID = 'sqkkyzx-dingtalk-app';
export const APP_PATH = '/a/' + PLUGIN_ID;
export const SETTINGS_PATH = '/plugins/' + PLUGIN_ID;
export const RESOURCE_PATH = '/api/plugins/' + PLUGIN_ID + '/resources';
export const SIGNATURE_HEADER = 'X-Alert-Signature';
export const TIMESTAMP_HEADER = 'X-Alert-Timestamp';
export const LOCAL_GRAFANA_ORIGIN = 'http://127.0.0.1:3000';
export type WebhookTarget = 'local' | 'site';

export function isWebhookTargetConfirmed(target: WebhookTarget | null, localConfirmed: boolean): target is WebhookTarget {
  return target === 'site' || (target === 'local' && localConfirmed);
}

export const RECEIVER_API = 'notifications.alerting.grafana.app/v1beta1';

export interface Channel {
  id: string;
  name: string;
  groupId: string;
  templateId: string;
  fieldMap?: Record<string, string>;
}

export interface Settings {
  clientId: string;
  channels: Channel[];
  retentionDays: number;
  repeatMode: 'update' | 'ignore';
}

export interface PluginSettings {
  enabled: boolean;
  jsonData?: Partial<Settings>;
  secureJsonFields?: Record<string, boolean>;
}

export interface NotificationRecord {
  id: string;
  channel: string;
  title: string;
  status: string;
  delivery: 'queued' | 'sent' | 'retrying' | 'failed' | 'skipped';
  attempts: number;
  canConfirm: boolean;
  error?: string;
  updatedAt: string;
}

export const initialSettings: Settings = {
  clientId: '',
  channels: [],
  retentionDays: 30,
  repeatMode: 'update',
};

export const emptyChannel: Channel = { id: '', name: '', groupId: '', templateId: '' };

const firingPreview = {
  title: '设备心跳告警',
  status: 'firing',
  statusText: '告警中',
  color: 'red',
  device: 'device-01',
  summary: '采集器停止上报',
  description: '过去 5 分钟未收到设备心跳。',
  startsAt: '2026-01-01 08:00:00',
  endsAt: '',
  duration: '00:05:00',
  reason: '',
  note: '',
  dashboardURL: 'https://example.com/d/device-health',
  generatorURL: 'https://example.com/alerting/grafana/device-heartbeat/view',
  severity: 'warning',
} as const;

const resolvedPreview = {
  ...firingPreview,
  status: 'resolved',
  statusText: '告警已解除',
  color: 'green',
  endsAt: '2026-01-01 08:12:00',
  duration: '00:12:00',
  note: '设备已恢复上报。',
} as const;

const previewScenarios = {
  firing: firingPreview,
  resolved: resolvedPreview,
  review: {
    ...resolvedPreview,
    statusText: '已解除·请核实',
    color: 'orange',
    endsAt: '2026-01-01 08:09:00',
    duration: '00:09:00',
    reason: 'MissingSeries',
    note: '请核实监测数据和规则状态。',
  },
} as const;

export type PreviewState = keyof typeof previewScenarios;

export function getCardPreview(state: PreviewState, fieldMap: Record<string, string>) {
  const card = previewScenarios[state];
  const fields = Object.entries(card);
  const payload = Object.fromEntries(fields.map(([source, value]) => [fieldMap[source] ?? source, value]));
  return { card, fields, payload };
}

export function validateSettings(settings: Settings): string | undefined {
  if (!Number.isInteger(settings.retentionDays) || settings.retentionDays < 1 || settings.retentionDays > 365) {
    return '记录保留天数须为 1 到 365 的整数。';
  }

  const identifiers = new Set<string>();
  const names = new Set<string>();
  for (const [index, channel] of settings.channels.entries()) {
    const prefix = '渠道 ' + (index + 1) + '：';
    if (!/^[a-z0-9][a-z0-9-]{0,39}$/.test(channel.id)) {
      return prefix + 'ID 须以小写英文字母或数字开头，最多 40 位，可包含连字符。';
    }
    if (!channel.name || !channel.groupId || !channel.templateId) {
      return prefix + '请填写联系点名称、群会话 ID 和模板 ID。';
    }
    if (identifiers.has(channel.id) || names.has(channel.name)) {
      return prefix + '渠道 ID 和联系点名称须各自唯一。';
    }
    identifiers.add(channel.id);
    names.add(channel.name);

    const fieldMap = channel.fieldMap ?? {};
    if (Object.keys(fieldMap).some((source) => !Object.hasOwn(firingPreview, source))) {
      return prefix + '模板映射含有未知的来源字段。';
    }
    const targets = Object.keys(firingPreview).map((source) => fieldMap[source] ?? source);
    const encoder = new TextEncoder();
    if (targets.some((name) => !name.trim() || encoder.encode(name).length > 100)) {
      return prefix + '模板变量名须包含非空字符，且最多 100 字节。';
    }
    if (new Set(targets).size !== targets.length) {
      return prefix + '每个钉钉模板变量只能映射一个来源字段。';
    }
  }
  return undefined;
}

export function validHmacSecret(value: string): boolean {
  return /^[\x20-\x7e]{32,}$/.test(value);
}

export function buildReceiver(channel: Channel, url: string, hmacSecret: string, webhookToken: string) {
  return {
    apiVersion: RECEIVER_API,
    kind: 'Receiver',
    metadata: { name: 'dingtalk-' + channel.id },
    spec: {
      title: channel.name,
      integrations: [
        {
          type: 'webhook',
          version: 'v1',
          disableResolveMessage: false,
          settings: {
            url,
            httpMethod: 'POST',
            maxAlerts: 0,
            authorization_scheme: 'Bearer',
            authorization_credentials: webhookToken,
            hmacConfig: {
              secret: hmacSecret,
              header: SIGNATURE_HEADER,
              timestampHeader: TIMESTAMP_HEADER,
            },
          },
        },
      ],
    },
  };
}
