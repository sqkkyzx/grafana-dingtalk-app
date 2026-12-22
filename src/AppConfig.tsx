import { getBackendSrv } from '@grafana/runtime';
import React, { FormEvent, useEffect, useState } from 'react';
import { Alert, Button, Field, Input, LinkButton, RadioButtonGroup, Spinner, Switch, useStyles2 } from '@grafana/ui';
import { checkConnection, getSettings, isAdmin, localPath, saveSettings } from './api';
import { APP_PATH, RESOURCE_PATH, Channel, emptyChannel, initialSettings, PluginSettings, Settings, validHmacSecret, validateSettings } from './model';
import { ChannelEditor } from './ChannelEditor';
import { getStyles } from './styles';

interface ChannelDraft {
  key: number;
  data: Channel;
}

export function AppConfig() {
  if (!isAdmin()) {
    return <Alert severity="error" title="仅当前组织管理员可以编辑应用配置" />;
  }
  return <ConfigForm />;
}

function ConfigForm() {
  const styles = useStyles2(getStyles);
  const [saved, setSaved] = useState<PluginSettings>();
  const [settings, setSettings] = useState<Settings>(initialSettings);
  const [enabled, setEnabled] = useState(false);
  const [channels, setChannels] = useState<ChannelDraft[]>([]);
  const [nextKey, setNextKey] = useState(0);
  const [clientSecret, setClientSecret] = useState('');
  const [hmacSecret, setHmacSecret] = useState('');
  const [pending, setPending] = useState(false);
  const [error, setError] = useState('');
  const [notice, setNotice] = useState('');

  useEffect(() => {
    let current = true;
    getSettings().then((result) => {
      if (current) {
        const loaded = { ...initialSettings, ...result.jsonData };
        setSaved(result);
        setEnabled(result.enabled);
        setSettings(loaded);
        setChannels(loaded.channels.map((data, key) => ({ data, key })));
        setNextKey(loaded.channels.length);
      }
    }).catch(() => {
      if (current) {
        setError('无法加载应用配置，请刷新页面重试。');
      }
    });
    return () => { current = false; };
  }, []);

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const data: Settings = {
      ...settings,
      clientId: settings.clientId.trim(),
      channels: channels.map(({ data: channel }) => ({
        ...channel,
        id: channel.id.trim(),
        name: channel.name.trim(),
        groupId: channel.groupId.trim(),
        templateId: channel.templateId.trim(),
      })),
    };
    const invalid = validateSettings(data);
    setError('');
    setNotice('');
    if (invalid) {
      setError(invalid);
      return;
    }
    if (enabled && data.channels.length === 0) {
      setError('启用前请至少添加一个钉钉群渠道。');
      return;
    }
    if (enabled && (!data.clientId || (!clientSecret && !saved?.secureJsonFields?.clientSecret))) {
      setError('启用前请填写 Client ID 和 Client Secret。');
      return;
    }
    if ((hmacSecret && !validHmacSecret(hmacSecret)) || (enabled && !hmacSecret && !saved?.secureJsonFields?.hmacSecret)) {
      setError('请填写至少 32 个可打印 ASCII 字符的 Webhook 签名密钥。');
      return;
    }

    const secureJsonData: Record<string, string> = {};
    if (clientSecret) {
      secureJsonData.clientSecret = clientSecret;
    }
    if (hmacSecret) {
      secureJsonData.hmacSecret = hmacSecret;
    }
    setPending(true);
    let paused = false;
    const control = (action: 'pause' | 'resume') =>
      getBackendSrv().post(RESOURCE_PATH + '/' + action, {}, { showErrorAlert: false, showSuccessAlert: false });
    try {
      if (saved?.enabled) {
        await control('pause');
        paused = true;
      }
      await saveSettings(enabled, data, secureJsonData);
      if (enabled) {
        try {
          await control('resume');
        } catch {
          setError('配置已保存，通知队列未就绪。请检查应用配置和数据目录权限，然后刷新本页。');
          return;
        }
      }
      // Refresh Grafana's cached app metadata as well as the form. Otherwise
      // its own Enable/Disable button can overwrite the new channel list.
      setClientSecret('');
      setHmacSecret('');
      setNotice('应用配置已保存，正在刷新插件状态。');
      window.location.reload();
    } catch {
      if (paused) {
        try {
          await control('resume');
        } catch {
          setError('保存失败，未能恢复通知队列。请刷新、核对配置并重新保存。');
          return;
        }
      }
      setError('保存应用配置失败，请检查组织权限后重试。');
    } finally {
      setPending(false);
    }
  }

  async function check() {
    setError('');
    setNotice('');
    setPending(true);
    try {
      await checkConnection();
      setNotice('已成功使用保存的凭据获取钉钉访问令牌。');
    } catch {
      setError('验证失败。请核对已保存的钉钉应用凭据和 Grafana 服务器的网络连接。');
    } finally {
      setPending(false);
    }
  }

  function generateHmac() {
    const bytes = crypto.getRandomValues(new Uint8Array(32));
    setHmacSecret(Array.from(bytes, (byte) => byte.toString(16).padStart(2, '0')).join(''));
    setError('');
    setNotice('签名密钥已生成，请复制后保存。');
  }

  async function copyHmac() {
    try {
      await navigator.clipboard.writeText(hmacSecret);
      setNotice('签名密钥已复制。');
    } catch {
      setError('浏览器无法访问剪贴板，请在支持剪贴板的安全连接中打开 Grafana。');
    }
  }

  if (!saved) {
    return error ? <Alert severity="error" title={error} /> : <Spinner />;
  }

  return (
    <form className={styles.content} onSubmit={submit}>
      {error && <Alert severity="error" title={error} />}
      {notice && <Alert severity="success" title={notice} />}
      <fieldset disabled={pending} className={styles.fieldset}>
        <section className={styles.panel}>
          <div className={styles.row}>
            <h2>应用凭据</h2>
            {saved.enabled && <Button type="button" variant="secondary" icon="link" onClick={check}>检查连通性</Button>}
          </div>
          <div className={styles.grid}>
            <Field label="启用应用" description="保存后可从 Grafana 打开通知管理。">
              <Switch value={enabled} onChange={(event) => setEnabled(event.currentTarget.checked)} />
            </Field>
            <Field label="Client ID">
              <Input value={settings.clientId} onChange={(event) => setSettings({ ...settings, clientId: event.currentTarget.value })} />
            </Field>
            <Field label="Client Secret" description={saved.secureJsonFields?.clientSecret ? '已保存。留空时保留当前密钥。' : '钉钉应用的 Client Secret。'}>
              <Input type="password" autoComplete="new-password" value={clientSecret} onChange={(event) => setClientSecret(event.currentTarget.value)} />
            </Field>
            <div>
              <Field label="Webhook 签名密钥" description={saved.secureJsonFields?.hmacSecret
                ? '已保存。轮换后，现有联系点也需要更新。'
                : '联系点使用同一密钥签署告警，至少 32 个字符。'}>
                <Input type="password" autoComplete="new-password" value={hmacSecret} onChange={(event) => setHmacSecret(event.currentTarget.value)} />
              </Field>
              <div className={styles.fieldActions}>
                <Button type="button" variant="secondary" onClick={generateHmac}>生成密钥</Button>
                <Button type="button" variant="secondary" icon="copy" disabled={!hmacSecret} onClick={copyHmac}>复制密钥</Button>
              </div>
            </div>
          </div>
        </section>

        <section className={styles.panel}>
          <div className={styles.row}>
            <h2>群渠道</h2>
            <Button type="button" variant="secondary" icon="plus" onClick={() => {
              setChannels([...channels, { key: nextKey, data: { ...emptyChannel } }]);
              setNextKey(nextKey + 1);
            }}>添加渠道</Button>
          </div>
          {channels.length === 0 && <p className={styles.muted}>添加接收告警的钉钉群，配置每个群使用的卡片模板。</p>}
          {channels.map(({ key, data }, index) => (
            <ChannelEditor
              key={key}
              channel={data}
              index={index}
              onChange={(channel) => setChannels(channels.map((draft) => draft.key === key ? { key, data: channel } : draft))}
              onRemove={() => setChannels(channels.filter((draft) => draft.key !== key))}
            />
          ))}
        </section>

        <section className={styles.panel}>
          <h2>投递与记录</h2>
          <div className={styles.grid}>
            <Field label="重复告警处理">
              <RadioButtonGroup
                value={settings.repeatMode}
                options={[{ label: '更新原卡片', value: 'update' as const }, { label: '忽略重复通知', value: 'ignore' as const }]}
                onChange={(repeatMode) => setSettings({ ...settings, repeatMode })}
              />
            </Field>
            <Field label="记录保留天数" description="仅清理已解除且已发送或已跳过的记录，保留 1 到 365 天。">
              <Input type="number" min={1} max={365} step={1} required value={Number.isNaN(settings.retentionDays) ? '' : settings.retentionDays}
                onChange={(event) => setSettings({ ...settings, retentionDays: event.currentTarget.valueAsNumber })} />
            </Field>
          </div>
        </section>

        <div className={styles.fieldActions}>
          <Button type="submit" disabled={pending} icon="save">{pending ? '处理中…' : '保存配置'}</Button>
          {saved.enabled && <LinkButton variant="secondary" href={localPath(APP_PATH)}>打开通知管理</LinkButton>}
        </div>
      </fieldset>
    </form>
  );
}
