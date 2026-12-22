import React, { useCallback, useEffect, useState } from 'react';
import { PluginPage } from '@grafana/runtime';
import { Alert, Badge, Button, Checkbox, Combobox, Field, Input, LinkButton, Modal, Spinner, useStyles2 } from '@grafana/ui';
import { checkConnection, confirmOriginalCard, getRecords, getSettings, isAdmin, localPath, retryRecord } from './api';
import { ContactPointDialog } from './ContactPointDialog';
import { Channel, NotificationRecord, SETTINGS_PATH } from './model';
import { getStyles } from './styles';

const deliveries = {
  queued: { label: '待发送', color: 'blue' },
  sent: { label: '已发送', color: 'green' },
  retrying: { label: '等待重试', color: 'orange' },
  failed: { label: '发送失败', color: 'red' },
  skipped: { label: '已跳过', color: 'purple' },
} as const;
const dateFormat = new Intl.DateTimeFormat('zh-CN', { dateStyle: 'short', timeStyle: 'medium' });

export function AppRoot() {
  return (
    <PluginPage pageNav={{ text: '钉钉告警', id: 'dingtalk-notifications', icon: 'comment-alt-message' }}>
      {isAdmin() ? <Notifications /> : <Alert severity="error" title="仅当前组织管理员可以管理通知" />}
    </PluginPage>
  );
}

function Notifications() {
  const styles = useStyles2(getStyles);
  const [channels, setChannels] = useState<Channel[]>([]);
  const [records, setRecords] = useState<NotificationRecord[]>();
  const [createdToday, setCreatedToday] = useState<number>();
  const [pending, setPending] = useState<'refresh' | 'check' | 'retry' | 'confirm' | undefined>();
  const [channelFilter, setChannelFilter] = useState('');
  const [deliveryFilter, setDeliveryFilter] = useState('');
  const [query, setQuery] = useState('');
  const [wizard, setWizard] = useState(false);
  const [originalCardRecord, setOriginalCardRecord] = useState<NotificationRecord>();
  const [foundOriginalCard, setFoundOriginalCard] = useState(false);
  const [confirmationError, setConfirmationError] = useState('');
  const [error, setError] = useState('');
  const [notice, setNotice] = useState('');

  const refresh = useCallback(async () => {
    setPending('refresh');
    const [settings, notifications] = await Promise.allSettled([getSettings(), getRecords()]);
    if (settings.status === 'fulfilled') {
      setChannels(settings.value.jsonData?.channels ?? []);
    }
    if (notifications.status === 'fulfilled') {
      setRecords(notifications.value.records ?? []);
      setCreatedToday(notifications.value.createdToday);
    }
    const complete = settings.status === 'fulfilled' && notifications.status === 'fulfilled';
    if (!complete) {
      setError('部分数据加载失败，请检查应用配置并重试。');
    }
    setPending(undefined);
  }, []);

  useEffect(() => {
    void refresh();
  }, [refresh]);

  async function check() {
    setPending('check');
    setError('');
    setNotice('');
    try {
      await checkConnection();
      setNotice('已成功使用保存的凭据获取钉钉访问令牌。');
    } catch {
      setError('验证失败。请核对应用凭据和 Grafana 服务器的网络连接。');
    } finally {
      setPending(undefined);
    }
  }

  async function retry(id: string) {
    setPending('retry');
    setError('');
    setNotice('');
    try {
      await retryRecord(id);
      setNotice('已加入重试队列。刷新记录可查看最新状态。');
    } catch {
      setError('重试请求失败。请刷新记录并检查当前投递状态。');
      setPending(undefined);
      return;
    }
    await refresh();
  }

  function openOriginalCardConfirmation(record: NotificationRecord) {
    setFoundOriginalCard(false);
    setConfirmationError('');
    setOriginalCardRecord(record);
  }

  async function confirmCard() {
    if (!originalCardRecord?.canConfirm || !foundOriginalCard || pending) {
      return;
    }

    setPending('confirm');
    setConfirmationError('');
    setNotice('');
    setError('');
    try {
      await confirmOriginalCard(originalCardRecord.id);
      setOriginalCardRecord(undefined);
      setNotice('已将原卡更新加入队列。刷新记录可查看投递状态。');
    } catch {
      setConfirmationError('确认请求未通过。请检查记录是否仍可确认。');
      setPending(undefined);
      return;
    }
    await refresh();
  }

  const channelNames = new Map(channels.map(({ id, name }) => [id, name]));
  for (const record of records ?? []) {
    if (!channelNames.has(record.channel)) {
      channelNames.set(record.channel, record.channel);
    }
  }
  const originalChannel = channels.find(({ id }) => id === originalCardRecord?.channel);
  const filtered = (records ?? []).filter((record) =>
    (!channelFilter || record.channel === channelFilter) &&
    (!deliveryFilter || record.delivery === deliveryFilter) &&
    record.title.toLocaleLowerCase().includes(query.trim().toLocaleLowerCase())
  );

  return (
    <div className={styles.content}>
      {error && <Alert severity="error" title={error} />}
      {notice && <Alert severity="success" title={notice} />}
      <div className={styles.stats}>
        <section className={styles.panel}><h2>今日新增卡片</h2><strong className={styles.metric}>{createdToday ?? '—'}</strong><p className={styles.muted}>UTC+8</p></section>
        <section className={styles.panel}><h2>已配置渠道</h2><strong className={styles.metric}>{channels.length}</strong></section>
        <section className={styles.panel}><h2>待发送或重试</h2><strong className={styles.metric}>{records?.filter(({ delivery }) => delivery === 'queued' || delivery === 'retrying').length ?? '—'}</strong><p className={styles.muted}>最近 200 条记录</p></section>
        <section className={styles.panel}><h2>失败记录</h2><strong className={styles.metric}>{records?.filter(({ delivery }) => delivery === 'failed').length ?? '—'}</strong><p className={styles.muted}>最近 200 条记录</p></section>
      </div>

      <section className={styles.panel}>
        <div className={styles.row}>
          <h2>联系点</h2>
          <div className={styles.fieldActions}>
            <Button type="button" variant="secondary" icon="link" disabled={Boolean(pending)} onClick={check}>检查连通性</Button>
            <LinkButton variant="secondary" href={localPath(SETTINGS_PATH + '?page=settings')} icon="cog">应用配置</LinkButton>
            <Button type="button" icon="plus" disabled={channels.length === 0 || Boolean(pending)} onClick={() => setWizard(true)}>创建联系点</Button>
          </div>
        </div>
        {channels.length === 0 && <p className={styles.muted}>请先在应用配置中添加渠道。</p>}
      </section>

      <section className={styles.panel}>
        <div className={styles.row}>
          <div><h2>通知记录</h2><p className={styles.muted}>最近 200 条，按更新时间排列</p></div>
          <Button type="button" variant="secondary" icon="sync" disabled={Boolean(pending)} onClick={() => { setError(''); void refresh(); }}>
            {pending === 'refresh' ? '正在刷新…' : '刷新'}
          </Button>
        </div>
        <div className={styles.grid}>
          <Field label="告警标题">
            <Input value={query} placeholder="搜索标题" onChange={(event) => setQuery(event.currentTarget.value)} />
          </Field>
          <Field label="渠道">
            <Combobox value={channelFilter}
              options={[{ label: '全部渠道', value: '' }, ...Array.from(channelNames, ([value, label]) => ({ value, label }))]}
              onChange={({ value }) => setChannelFilter(value)} />
          </Field>
          <Field label="投递状态">
            <Combobox value={deliveryFilter}
              options={[{ label: '全部状态', value: '' }, ...Object.entries(deliveries).map(([value, { label }]) => ({ value, label }))]}
              onChange={({ value }) => setDeliveryFilter(value)} />
          </Field>
        </div>
        {!records && pending === 'refresh' && <Spinner />}
        {records && records.length === 0 && <p className={styles.muted}>收到告警后，投递记录会显示在这里。</p>}
        {records && records.length > 0 && filtered.length === 0 && <p className={styles.muted}>没有符合筛选条件的记录。</p>}
        {filtered.length > 0 && (
          <div className={styles.scroll}>
            <table className={styles.table}>
              <thead><tr><th scope="col">告警</th><th scope="col">渠道</th><th scope="col">投递状态</th><th scope="col">尝试次数</th><th scope="col">更新时间</th><th scope="col">详情</th></tr></thead>
              <tbody>
                {filtered.map((record) => (
                  <RecordRow
                    key={record.id}
                    record={record}
                    channel={channelNames.get(record.channel)}
                    busy={Boolean(pending)}
                    onRetry={retry}
                    onConfirm={openOriginalCardConfirmation}
                  />
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>
      {wizard && (
        <ContactPointDialog channels={channels} onDismiss={() => setWizard(false)} onCreated={(name) => {
          setWizard(false);
          setError('');
          setNotice('已保存联系点「' + name + '」，尚未测试 Webhook 投递。');
        }} />
      )}
      {originalCardRecord && (
        <Modal
          isOpen
          title="确认已找到原卡"
          onDismiss={() => pending !== 'confirm' && setOriginalCardRecord(undefined)}
        >
          <div className={styles.fieldset}>
            <Alert severity="warning" title="仅在对应钉钉群里找到这条告警的原卡后使用">
              确认后会更新该原卡，不会发送新消息。
            </Alert>
            {confirmationError && <Alert severity="error" title={confirmationError} />}
            <div className={styles.panel}>
              <p><strong>告警标题</strong> {originalCardRecord.title}</p>
              <p><strong>渠道</strong> {originalChannel?.name} <code>{originalCardRecord.channel}</code></p>
              <p><strong>卡片记录 ID</strong></p>
              <div className={styles.recordDetails}><code>{originalCardRecord.id}</code></div>
            </div>
            <Checkbox
              label="我已人工核实这条告警的原卡在对应钉钉群中"
              value={foundOriginalCard}
              disabled={pending === 'confirm'}
              onChange={(event) => setFoundOriginalCard(event.currentTarget.checked)}
            />
            <Modal.ButtonRow>
              <Button variant="secondary" disabled={pending === 'confirm'} onClick={() => setOriginalCardRecord(undefined)}>取消</Button>
              <Button disabled={!foundOriginalCard || Boolean(pending)} onClick={confirmCard}>确认更新原卡</Button>
            </Modal.ButtonRow>
          </div>
        </Modal>
      )}
    </div>
  );
}

function RecordRow({ record, channel, busy, onRetry, onConfirm }: {
  record: NotificationRecord;
  channel?: string;
  busy: boolean;
  onRetry: (id: string) => void;
  onConfirm: (record: NotificationRecord) => void;
}) {
  const styles = useStyles2(getStyles);
  const delivery = deliveries[record.delivery];
  const date = Date.parse(record.updatedAt);
  return (
    <tr>
      <td><strong>{record.title}</strong><br /><span className={styles.muted}>{record.status === 'resolved' ? '已解除' : '告警中'}</span></td>
      <td>{channel}</td>
      <td>{delivery ? <Badge text={delivery.label} color={delivery.color} /> : record.delivery}</td>
      <td>{record.attempts}</td>
      <td><time dateTime={record.updatedAt}>{Number.isFinite(date) ? dateFormat.format(date) : '—'}</time></td>
      <td>
        {record.error && <div className={styles.muted}>{record.error}</div>}
        {record.canConfirm && <p className={styles.muted}>已找到原卡时确认更新。核实群里没有原卡时可重试。</p>}
        {record.delivery === 'failed' && (
          <div className={styles.fieldActions}>
            {record.canConfirm && (
              <Button type="button" size="sm" variant="secondary" disabled={busy} onClick={() => onConfirm(record)}>
                已在群中找到原卡
              </Button>
            )}
            <Button type="button" size="sm" variant="secondary" disabled={busy} onClick={() => onRetry(record.id)}>重试</Button>
          </div>
        )}
        {record.id && (
          <details className={styles.recordDetails}>
            <summary>记录 ID <code>{record.id.length > 12 ? record.id.slice(0, 12) + '…' : record.id}</code></summary>
            <code>{record.id}</code>
          </details>
        )}
        {!record.id && !record.error && record.delivery !== 'failed' && '—'}
      </td>
    </tr>
  );
}
