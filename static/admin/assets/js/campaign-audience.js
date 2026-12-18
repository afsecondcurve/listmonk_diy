import { i18n, urls } from './main.js';
import * as u from './utils.js';

export function isEmailMessenger(messenger) {
  return messenger === 'email' || messenger?.startsWith('email-');
}

// 同一条自定义头可能含多个字段，只移除 Reply-To，避免连带删除其它配置。
export function splitReplyHeaders(headers) {
  const replies = [];
  if (!Array.isArray(headers)) return { headers, replies };
  const others = headers.flatMap((header) => {
    if (!header || typeof header !== 'object' || Array.isArray(header)) return [header];
    const entries = Object.entries(header).filter(([key, value]) => {
      if (key.trim().toLowerCase() !== 'reply-to') return true;
      replies.push(value);
      return false;
    });
    return entries.length ? [Object.fromEntries(entries)] : [];
  });
  return { headers: others, replies };
}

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

export function confirmAudience({ name, lists, count, send_at: sendAt, reply_to: replyTo, custom_reply: custom }) {
  if (count === 0) {
    u.toast(i18n.t('campaigns.audienceEmpty'), 'danger');
    return false;
  }
  let message = i18n.ts(sendAt ? 'campaigns.confirmScheduleAudience' : 'campaigns.confirmAudience', {
    lists, count: u.formatNumber(count), time: u.niceDate(sendAt, true), name,
  });
  if (replyTo !== undefined) {
    const address = replyTo || i18n.t(custom ? 'campaigns.replyCustom' : 'campaigns.replyChannel');
    message += `\n${i18n.t('campaigns.replyAddress')}: ${address}`;
  }
  return u.confirm(message, { focusCancel: true });
}
