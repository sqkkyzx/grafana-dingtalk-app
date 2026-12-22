import { AppPlugin } from '@grafana/data';
import { AppConfig } from './AppConfig';
import { AppRoot } from './AppRoot';

export const plugin = new AppPlugin().setRootPage(AppRoot).addConfigPage({
  title: '应用配置',
  id: 'settings',
  body: AppConfig,
});
