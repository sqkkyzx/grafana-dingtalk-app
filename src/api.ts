import { config, getBackendSrv } from '@grafana/runtime';
import {
  buildReceiver,
  Channel,
  isWebhookTargetConfirmed,
  LOCAL_GRAFANA_ORIGIN,
  NotificationRecord,
  PLUGIN_ID,
  PluginSettings,
  RECEIVER_API,
  RESOURCE_PATH,
  Settings,
  WebhookTarget,
} from './model';

const options = { showErrorAlert: false, showSuccessAlert: false };
const settingsUrl = '/api/plugins/' + PLUGIN_ID + '/settings';

export function isAdmin(): boolean {
  return config.bootData.user.orgRole === 'Admin';
}

export function localPath(path: string): string {
  return config.appSubUrl + path;
}

export function getSettings(): Promise<PluginSettings> {
  return getBackendSrv().get(settingsUrl, undefined, undefined, options);
}

export async function saveSettings(enabled: boolean, jsonData: Settings, secureJsonData: Record<string, string>) {
  await getBackendSrv().post(settingsUrl, { enabled, pinned: enabled, jsonData, secureJsonData }, options);
}

export function getRecords(): Promise<{ records: NotificationRecord[]; createdToday: number }> {
  return getBackendSrv().get(RESOURCE_PATH + '/records', undefined, undefined, options);
}

export async function checkConnection() {
  await getBackendSrv().post(RESOURCE_PATH + '/check', {}, options);
}

export async function retryRecord(id: string) {
  await getBackendSrv().post(RESOURCE_PATH + '/retry', { id }, options);
}

export async function confirmOriginalCard(id: string) {
  const result = await getBackendSrv().post<{ ok: boolean }>(RESOURCE_PATH + '/confirm', { id, confirmed: true }, options);
  if (result?.ok !== true) {
    throw new Error('原卡确认未返回成功状态。');
  }
}

export function webhookUrl(target: WebhookTarget) {
  const origin = target === 'local' ? LOCAL_GRAFANA_ORIGIN : window.location.origin;
  if (target === 'site' && window.location.protocol !== 'https:') {
    throw new Error('当前站点需要通过 HTTPS 访问。');
  }
  const url = new URL(localPath(RESOURCE_PATH + '/alerts'), origin);
  if (url.origin !== origin) {
    throw new Error('Webhook URL 与所选 Grafana 地址不一致。');
  }
  return url.toString();
}

async function verifyIngressToken(token: string) {
  try {
    const origin = window.location.origin;
    const url = new URL(localPath(RESOURCE_PATH + '/ingress-identity'), origin);
    if (url.origin !== origin) {
      throw new Error('不允许跨站校验令牌。');
    }
    const response = await fetch(url, {
      method: 'GET',
      headers: { Authorization: 'Bearer ' + token },
      credentials: 'omit',
      redirect: 'error',
      cache: 'no-store',
    });
    if (!response.ok) {
      throw new Error('令牌校验失败。');
    }
    const identity: { ok?: boolean; orgId?: number } = await response.json();
    if (!identity.ok || identity.orgId !== config.bootData.user.orgId) {
      throw new Error('令牌不属于当前组织。');
    }
  } catch {
    throw new Error('令牌验证失败，请使用当前组织可访问本应用的专用低权限服务账号令牌。');
  }
}

interface ReceiverList {
  metadata?: { continue?: string };
  items: Array<{ spec: { title: string } }>;
}

export async function createContactPoint(
  channel: Channel,
  target: WebhookTarget,
  hmacSecret: string,
  webhookToken: string,
  localConfirmed: boolean,
) {
  if (!isWebhookTargetConfirmed(target, localConfirmed)) {
    throw new Error('请确认 Grafana 本机监听端口和子路径。');
  }
  const url = webhookUrl(target);
  const namespace = encodeURIComponent(config.namespace);
  const path = '/apis/' + RECEIVER_API + '/namespaces/' + namespace + '/receivers';
  try {
    await getBackendSrv().post(RESOURCE_PATH + '/verify', { hmacSecret }, options);
  } catch {
    throw new Error('签名密钥验证失败，请输入当前应用配置中保存的密钥。');
  }

  await verifyIngressToken(webhookToken);

  let continuation: string | undefined;
  do {
    const page: ReceiverList = await getBackendSrv().get<ReceiverList>(
      path, continuation ? { continue: continuation } : undefined, undefined, options
    );
    if (page.items.some(({ spec }) => spec.title === channel.name)) {
      throw new Error('当前组织已有同名联系点。请先检查它的配置。');
    }
    continuation = page.metadata?.continue;
  } while (continuation);

  try {
    await getBackendSrv().post(path, buildReceiver(channel, url, hmacSecret, webhookToken), options);
  } catch (error) {
    if (isStatus(error, 409)) {
      throw new Error('联系点已存在，请在 Grafana 联系点页面查看。');
    }
    throw new Error('创建联系点失败。请核对组织权限、Webhook 地址和联系点名称。');
  }
}

function isStatus(error: unknown, status: number): boolean {
  return typeof error === 'object' && error !== null && 'status' in error && error.status === status;
}
