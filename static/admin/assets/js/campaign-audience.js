import { i18n, urls } from './main.js';
import * as u from './utils.js';

// 快速切换名单可中止上次请求；失败由调用方按后台语言展示，不把未知人数当作零。
export async function getAudience(id, selection, signal) {
  const path = selection ? '/campaigns/audience' : `/campaigns/${id}/audience`;
  const resp = await fetch(`${urls.api}${path}`, {
    method: selection ? 'POST' : 'GET',
    body: selection ? JSON.stringify(selection) : null,
    headers: { Accept: 'application/json', 'Content-Type': 'application/json' },
    signal,
  });
  const data = resp.ok && (await resp.json()).data;
  if (!Number.isSafeInteger(data?.count) || data.count < 0) {
    throw new Error(i18n.t('campaigns.audienceError'));
  }
  return data;
}

export function confirmAudience({ name, lists, count, send_at: sendAt }) {
  if (count === 0) {
    u.toast(i18n.t('campaigns.audienceEmpty'), 'danger');
    return false;
  }
  return u.confirm(i18n.ts(sendAt ? 'campaigns.confirmScheduleAudience' : 'campaigns.confirmAudience', {
    lists, count: u.formatNumber(count), time: u.niceDate(sendAt, true), name,
  }), { focusCancel: true });
}
