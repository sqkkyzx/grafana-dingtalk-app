import { strict as assert } from 'node:assert';
import { test } from 'node:test';
import {
  buildReceiver,
  Channel,
  getCardPreview,
  initialSettings,
  isWebhookTargetConfirmed,
  RECEIVER_API,
  SIGNATURE_HEADER,
  TIMESTAMP_HEADER,
  validHmacSecret,
  validateSettings,
} from './model';

const channel: Channel = { id: 'devices', name: '设备告警', groupId: 'group-id', templateId: 'template-id' };

test('validates unique channel IDs and contact point names', () => {
  assert.equal(validateSettings({ ...initialSettings, channels: [channel] }), undefined);
  assert.match(validateSettings({
    ...initialSettings,
    channels: [channel, { ...channel, name: '设备恢复' }],
  }) ?? '', /唯一/);
  assert.match(validateSettings({
    ...initialSettings,
    channels: [channel, { ...channel, id: 'other' }],
  }) ?? '', /唯一/);
});

test('validates retention boundaries and rejects incomplete channels', () => {
  assert.equal(validateSettings({ ...initialSettings, retentionDays: 1 }), undefined);
  assert.equal(validateSettings({ ...initialSettings, retentionDays: 365 }), undefined);
  for (const retentionDays of [0, 366, 3.5, NaN]) {
    assert.match(validateSettings({ ...initialSettings, retentionDays }) ?? '', /保留天数/);
  }
  assert.match(validateSettings({ ...initialSettings, channels: [{ ...channel, templateId: '' }] }) ?? '', /模板 ID/);
});

test('validates the effective field mapping against default names and byte limits', () => {
  const withMap = (fieldMap: Record<string, string>) => validateSettings({
    ...initialSettings,
    channels: [{ ...channel, fieldMap }],
  });
  assert.equal(withMap({ title: 'headline' }), undefined);
  assert.equal(withMap({ title: 'summary', summary: 'title' }), undefined);
  assert.equal(withMap({ title: '中'.repeat(33) + 'x' }), undefined);
  assert.match(withMap({ title: 'summary' }) ?? '', /一个来源/);
  assert.match(withMap({ title: '中'.repeat(34) }) ?? '', /100 字节/);
  assert.match(withMap({ title: ' ' }) ?? '', /非空/);
  assert.match(withMap({ missing: 'headline' }) ?? '', /未知/);
});

test('requires a printable ASCII HMAC secret of at least 32 characters', () => {
  assert.equal(validHmacSecret('a'.repeat(32)), true);
  assert.equal(validHmacSecret('a'.repeat(31)), false);
  for (const suffix of ['钉', '\n', '\u007f']) {
    assert.equal(validHmacSecret('a'.repeat(32) + suffix), false);
  }
});

test('constructs a new receiver with recovery, all alerts and both HMAC headers', () => {
  const url = 'http://127.0.0.1:3000/grafana/api/plugins/sqkkyzx-dingtalk-app/resources/alerts';
  const hmacSecret = 'a'.repeat(32);
  const webhookToken = 'test-fixture-token';
  const receiver = buildReceiver(channel, url, hmacSecret, webhookToken);
  assert.equal(receiver.apiVersion, RECEIVER_API);
  assert.equal(receiver.kind, 'Receiver');
  assert.deepEqual(receiver.metadata, { name: 'dingtalk-devices' });
  assert.equal(receiver.spec.title, channel.name);
  assert.deepEqual(receiver.spec.integrations, [{
    type: 'webhook',
    version: 'v1',
    disableResolveMessage: false,
    settings: {
      url,
      httpMethod: 'POST',
      maxAlerts: 0,
      authorization_scheme: 'Bearer',
      authorization_credentials: webhookToken,
      hmacConfig: { secret: hmacSecret, header: SIGNATURE_HEADER, timestampHeader: TIMESTAMP_HEADER },
    },
  }]);
});

test('previews firing, resolved and review using status fields from the alert card', () => {
  const firing = getCardPreview('firing', {});
  const resolved = getCardPreview('resolved', {});
  const review = getCardPreview('review', {});
  assert.equal(firing.card.statusText, '告警中');
  assert.equal(firing.payload.status, 'firing');
  assert.equal(firing.payload.color, 'red');
  assert.equal(firing.payload.endsAt, '');
  assert.equal(resolved.card.statusText, '告警已解除');
  assert.equal(resolved.payload.status, 'resolved');
  assert.equal(resolved.payload.color, 'green');
  assert.notEqual(resolved.payload.duration, firing.payload.duration);
  assert.equal(review.card.statusText, '已解除·请核实');
  assert.equal(review.payload.status, 'resolved');
  assert.equal(review.payload.color, 'orange');
  assert.notEqual(review.payload.reason, '');
  assert.notEqual(review.payload.note, resolved.payload.note);
});

test('uses the selected sample in both the field preview and aliased template JSON', () => {
  const preview = getCardPreview('review', { statusText: 'stateLabel', endsAt: 'finishedAt' });
  assert.equal(Object.fromEntries(preview.fields).statusText, preview.card.statusText);
  assert.equal(preview.payload.stateLabel, preview.card.statusText);
  assert.equal(preview.payload.finishedAt, preview.card.endsAt);
  assert.equal(preview.payload.title, preview.card.title);
  assert.equal(Object.hasOwn(preview.payload, 'statusText'), false);
  assert.equal(Object.hasOwn(preview.payload, 'endsAt'), false);
});

test('requires explicit consent before creating a contact point for the Grafana loopback address', () => {
  assert.equal(isWebhookTargetConfirmed(null, false), false);
  assert.equal(isWebhookTargetConfirmed(null, true), false);
  assert.equal(isWebhookTargetConfirmed('local', false), false);
  assert.equal(isWebhookTargetConfirmed('local', true), true);
  assert.equal(isWebhookTargetConfirmed('site', false), true);
});
