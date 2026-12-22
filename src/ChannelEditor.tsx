import React, { useState } from 'react';
import { Badge, Button, Field, Input, RadioButtonGroup, useStyles2 } from '@grafana/ui';
import { Channel, getCardPreview, PreviewState } from './model';
import { getStyles } from './styles';

interface Props {
  channel: Channel;
  index: number;
  onChange: (channel: Channel) => void;
  onRemove: () => void;
}

const previewStates = [
  { label: '告警中', value: 'firing' as const },
  { label: '已解除', value: 'resolved' as const },
  { label: '需核实', value: 'review' as const },
];

export function ChannelEditor({ channel, index, onChange, onRemove }: Props) {
  const styles = useStyles2(getStyles);
  const [expanded, setExpanded] = useState<boolean | undefined>(channel.id ? undefined : true);
  const [preview, setPreview] = useState(false);
  const targets = channel.fieldMap ?? {};
  const [previewState, setPreviewState] = useState<PreviewState>('firing');
  const { card, fields, payload } = getCardPreview(previewState, targets);

  function changeAlias(source: string, target: string) {
    const fieldMap = { ...targets };
    if (target === '') {
      delete fieldMap[source];
    } else {
      fieldMap[source] = target;
    }
    onChange({ ...channel, fieldMap });
  }

  return (
    <details className={styles.channel} open={expanded} onToggle={(event) => setExpanded(event.currentTarget.open)}>
      <summary>{channel.name || '渠道 ' + (index + 1)}</summary>
      <div className={styles.channelContent}>
        <div className={styles.grid}>
          <Field label="渠道 ID" description="用于识别渠道。关联投递记录后请保持此 ID。">
            <Input value={channel.id} maxLength={40} placeholder="operations" onChange={(event) => onChange({ ...channel, id: event.currentTarget.value })} />
          </Field>
          <Field label="联系点名称" description="须与 Grafana 联系点名称完全一致。">
            <Input value={channel.name} onChange={(event) => onChange({ ...channel, name: event.currentTarget.value })} />
          </Field>
          <Field label="群会话 ID" description="填写钉钉 openConversationId。">
            <Input value={channel.groupId} onChange={(event) => onChange({ ...channel, groupId: event.currentTarget.value })} />
          </Field>
          <Field label="卡片模板 ID">
            <Input value={channel.templateId} onChange={(event) => onChange({ ...channel, templateId: event.currentTarget.value })} />
          </Field>
        </div>
        <div className={styles.row}>
          <Button type="button" variant="secondary" aria-expanded={preview} onClick={() => setPreview(!preview)}>
            {preview ? '收起字段映射' : '编辑和预览字段映射'}
          </Button>
          <Button type="button" variant="destructive" fill="text" icon="trash-alt" onClick={onRemove}>移除渠道</Button>
        </div>
        {preview && (
          <div className={styles.channelContent}>
            <div className={styles.row}>
              <div>
                <h3 className={styles.previewHeading}>卡片预览</h3>
                <p className={styles.muted}>样式仅供示意，实际以所选钉钉模板为准。</p>
              </div>
              <RadioButtonGroup options={previewStates} value={previewState} onChange={setPreviewState} aria-label="预览状态" />
            </div>
            <div className={styles.grid}>
              <section className={styles.previewCard} data-preview-state={previewState} aria-label="模拟告警卡片">
                <div className={styles.row}>
                  <strong>{card.title}</strong>
                  <Badge text={card.statusText} color={card.color} />
                </div>
                <p>{card.summary}</p>
                <dl>
                  <dt>设备</dt><dd>{card.device}</dd>
                  <dt>触发时间</dt><dd>{card.startsAt}</dd>
                  {card.endsAt && <><dt>解除时间</dt><dd>{card.endsAt}</dd></>}
                  <dt>持续时间</dt><dd>{card.duration}</dd>
                  {card.reason && <><dt>状态原因</dt><dd><code>{card.reason}</code></dd></>}
                </dl>
                {card.note && <p className={styles.muted}>{card.note}</p>}
              </section>
              <details className={styles.previewPayload}>
                <summary>查看发送给模板的 JSON</summary>
                <pre className={styles.preview}>{JSON.stringify(payload, null, 2)}</pre>
              </details>
            </div>
            <p className={styles.muted}>钉钉模板变量留空时使用原字段名。</p>
            <div className={styles.scroll}>
              <table className={styles.table}>
                <thead><tr><th scope="col">来源字段</th><th scope="col">钉钉模板变量</th><th scope="col">示例值</th></tr></thead>
                <tbody>
                  {fields.map(([source, value]) => (
                    <tr key={source}>
                      <th scope="row"><code>{source}</code></th>
                      <td><Input aria-label={source + ' 对应的钉钉模板变量'} placeholder={source} value={targets[source] ?? ''} maxLength={100}
                        onChange={(event) => changeAlias(source, event.currentTarget.value)} /></td>
                      <td>{value || '—'}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          </div>
        )}
      </div>
    </details>
  );
}
