import React, { FormEvent, useState } from 'react';
import { Alert, Button, Checkbox, Field, Input, Modal, Combobox, useStyles2 } from '@grafana/ui';
import { createContactPoint, webhookUrl } from './api';
import { Channel, isWebhookTargetConfirmed, SIGNATURE_HEADER, TIMESTAMP_HEADER, validHmacSecret, WebhookTarget } from './model';
import { getStyles } from './styles';

interface Props {
  channels: Channel[];
  onDismiss: () => void;
  onCreated: (name: string) => void;
}

export function ContactPointDialog({ channels, onDismiss, onCreated }: Props) {
  const styles = useStyles2(getStyles);
  const [channelId, setChannelId] = useState(channels[0]?.id ?? '');
  const siteIsHttps = window.location.protocol === 'https:';
  const [target, setTarget] = useState<WebhookTarget | null>(siteIsHttps ? 'site' : null);
  const [localConfirmed, setLocalConfirmed] = useState(false);
  const [hmacSecret, setHmacSecret] = useState('');
  const [token, setToken] = useState('');
  const [confirmed, setConfirmed] = useState(false);
  const [pending, setPending] = useState(false);
  const [error, setError] = useState('');
  const channel = channels.find(({ id }) => id === channelId);

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!confirmed || !channel || pending || !isWebhookTargetConfirmed(target, localConfirmed)) {
      return;
    }
    if (!validHmacSecret(hmacSecret) || !token.trim()) {
      setError('请填写专用服务账号令牌和应用中已保存的签名密钥。');
      return;
    }

    setPending(true);
    setError('');
    try {
      await createContactPoint(channel, target, hmacSecret, token.trim(), localConfirmed);
      onCreated(channel.name);
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : '无法创建联系点，请检查当前组织的 Grafana 告警权限。');
      setConfirmed(false);
    } finally {
      setHmacSecret('');
      setToken('');
      setPending(false);
    }
  }

  return (
    <Modal isOpen title="创建 Grafana 联系点" onDismiss={() => !pending && onDismiss()}>
      <form onSubmit={submit}>
        <fieldset disabled={pending} className={styles.fieldset}>
          {error && <Alert severity="error" title={error} />}
          <Field label="通知渠道">
            <Combobox value={channelId} options={channels.map(({ id, name }) => ({ value: id, label: name }))}
              onChange={({ value }) => { setChannelId(value); setConfirmed(false); }} />
          </Field>
          <Field label="Grafana 接收地址" description="选择通知发送端能够访问的 Grafana 地址。">
            <Combobox<WebhookTarget> value={target} placeholder="选择接收地址" options={[
              ...(siteIsHttps ? [{ value: 'site' as const, label: '当前 Grafana HTTPS 站点' }] : []),
              { value: 'local', label: 'Grafana 本机（127.0.0.1:3000）' },
            ]} onChange={({ value }) => {
              setTarget(value);
              setLocalConfirmed(false);
              setConfirmed(false);
            }} />
          </Field>
          {target && <Field label="Webhook URL"><Input value={webhookUrl(target)} readOnly /></Field>}
          {target === 'local' && (
            <div className={styles.panel}>
              <p>请从发送通知的 Grafana 进程或容器核对回环地址。所选端口必须由 Grafana 监听，并提供上方 URL 的相同子路径。</p>
              <Checkbox
                label="我确认 127.0.0.1:3000 指向 Grafana，且上方子路径正确"
                value={localConfirmed}
                onChange={(event) => {
                  setLocalConfirmed(event.currentTarget.checked);
                  setConfirmed(false);
                }}
              />
            </div>
          )}
          <Field label="专用服务账号令牌" description="使用当前组织专用于 Webhook 的低权限服务账号令牌。">
            <Input type="password" required autoComplete="new-password" value={token}
              onChange={(event) => { setToken(event.currentTarget.value); setConfirmed(false); }} />
          </Field>
          <Field label="Webhook 签名密钥" description="输入应用配置中保存的同一个签名密钥。">
            <Input type="password" required autoComplete="new-password" value={hmacSecret}
              onChange={(event) => { setHmacSecret(event.currentTarget.value); setConfirmed(false); }} />
          </Field>
          <div className={styles.panel}>
            <span>签名头 <code>{SIGNATURE_HEADER}</code></span>
            <span>时间戳头 <code>{TIMESTAMP_HEADER}</code></span>
            <span>发送告警与恢复通知，包含通知批次内的全部告警。</span>
          </div>
          <Checkbox
            label={channel ? '确认在当前组织创建「' + channel.name + '」' : '确认创建联系点'}
            value={confirmed}
            onChange={(event) => setConfirmed(event.currentTarget.checked)}
          />
          <Modal.ButtonRow>
            <Button type="button" variant="secondary" onClick={onDismiss}>取消</Button>
            <Button type="submit" disabled={!confirmed || !channel || !hmacSecret || !token || pending || !isWebhookTargetConfirmed(target, localConfirmed)} icon="plus">
              {pending ? '正在创建…' : '确认创建'}
            </Button>
          </Modal.ButtonRow>
        </fieldset>
      </form>
    </Modal>
  );
}
