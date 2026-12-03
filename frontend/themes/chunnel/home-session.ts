import type { HomeSessionView } from './home-types';
import { $$ } from './home-dom';
import { paintHomeValue as paint, paintHomeAttribute as attribute } from './home-paint';

function integer(value: unknown): value is number { return Number.isSafeInteger(value); }

export function initHomeSession(featuresReady: () => boolean): HomeSessionView {
  const show = (selector: string, visible: boolean) => { $$(selector).forEach(node => paint(node, 'hidden', !visible)); };
  const text = (selector: string, value: string) => { $$(selector).forEach(node => paint(node, 'textContent', value)); };
  // The entry owns requests and lifecycle. This optional module only paints.
  let previousIdentity = 0;
  let messages = 0, notices = 0;
  const counts = (selector: string, value: number) => {
    $$(selector).forEach(element => { paint(element, 'hidden', !value); paint(element, 'textContent', value > 99 ? '99+' : String(value)); });
  };
  const unread = (messageCount: unknown, noticeCount: unknown) => {
    // A missing source retains this account's last known count. Identity
    // changes reset both first, so an outage can never show another account.
    if (integer(messageCount) && messageCount >= 0) messages = messageCount;
    if (integer(noticeCount) && noticeCount >= 0) notices = noticeCount;
    counts('[data-message-unread-count]', messages);
    counts('[data-unread-count]', notices);
    show('[data-unread-dot]', !!notices);
    show('[data-menu-unread]', !!(messages || notices));
    for (const [kind, count, label] of [['message', messages, '私信'], ['notification', notices, '通知']]) {
      $$(`[data-drawer-open="${kind}-drawer"]`).forEach((element) => attribute(element, 'aria-label', `打开${label}${count ? `，${count} 条未读` : ''}`));
    }
  };
  return { async paint(value, current, counts, progression) {
      if (!current()) return;
      const identity = value.authenticated ? Number(value.id) : 0;
      if (identity !== previousIdentity) {
        this.progressionOwner = 0;
        unread(0, 0);
        window.ChunnelHomeMember?.reset();
        if (!featuresReady()) text('[data-home-checkin-label]', identity ? '签到领取' : '登录后签到');
        if (identity) { text('[data-home-member-state]', '正在同步会员状态'); show('[data-home-member-state]', true); }
        previousIdentity = identity;
      }
      const name = identity && typeof value.name === 'string' ? value.name : '';
      const avatar = [...name][0] || '';
      show('[data-home-guest], [data-account-login], [data-account-register]', !identity);
      show('[data-home-member], [data-account-menu]', !!identity);
      text('[data-home-name], [data-account-name]', name);
      text('[data-home-member-avatar], [data-account-avatar]', avatar);
      show('[data-account-admin]', !!identity && value.can_admin === true);
      show('[data-account-publish]', !!identity && value.can_publish === true);
      await Promise.all([
        counts?.then(data => {
          if (current() && data?.user_id === String(identity)) unread(data.messages, data.notices);
        }),
        progression?.then(data => {
          if (!current()) return;
          if (data && window.ChunnelHomeMember?.paint(data, identity)) this.progressionOwner = identity;
          else { text('[data-home-member-state]', '会员状态暂不可用'); show('[data-home-member-state]', true); }
        }),
      ]);
  } };
}
