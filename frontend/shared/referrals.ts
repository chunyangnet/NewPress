import { object, text, integer, flag, errorMessage } from './account-data';
import { pageRequests } from './collection-runtime';
import { formFeedback } from './form-feedback';

function parseReferrals(value: unknown) {
  const data = object(value), seen = new Set<string>();
  if (data.ok !== true || !Array.isArray(data.items)) throw new Error('邀请结果未确认，请刷新邀请核对。');
  const items = data.items.map(value => {
    const item = object(value), id = text(item.id), status = text(item.status), url = text(item.url);
    if (!id || seen.has(id) || !['active', 'disabled', 'expired', 'exhausted', 'scheduled'].includes(status)) throw new Error('邀请数据格式错误，请刷新邀请核对。');
    seen.add(id);
    const expires_at = item.expires_at == null ? '' : text(item.expires_at);
    if (expires_at && !Number.isFinite(Date.parse(expires_at))) throw new Error('邀请有效期格式错误，请刷新邀请核对。');
    return { id, status, url, expires_at, code: text(item.code), used: integer(item.used), max_uses: integer(item.max_uses), enabled: flag(item.enabled) };
  });
  return { items, enabled: flag(data.enabled), invited: integer(data.invited), max_codes: integer(data.max_codes), daily_codes: integer(data.daily_codes), min_age_days: integer(data.min_age_days), verified_email: flag(data.verified_email), verified_phone: flag(data.verified_phone) };
}

export function mountReferrals(): void {
  const root = document.querySelector<HTMLElement>('[data-account-room][data-account-user]');
  const owner = Number(root?.dataset.accountUser), host = root?.querySelector<HTMLElement>('.account-side');
  if (!host || !Number.isSafeInteger(owner) || owner <= 0 || host.querySelector('[data-referrals]')) return;
  const section = document.createElement('section'); section.className = 'account-side-card'; section.dataset.referrals = '';
  const heading = document.createElement('h2'); heading.textContent = '邀请好友';
  const copy = document.createElement('p'), status = document.createElement('p'); status.setAttribute('role', 'status');
  const list = document.createElement('div');
  const generate = document.createElement('button'), claim = document.createElement('button'), refresh = document.createElement('button');
  generate.type = claim.type = 'button'; generate.className = claim.className = 'ui-button ui-button-secondary ui-button-small'; generate.textContent = '生成邀请码'; claim.textContent = '领取邀请奖励';
  refresh.type = 'button'; refresh.className = generate.className; refresh.textContent = '刷新邀请';
  const actions = document.createElement('div'); actions.className = 'account-shortcuts'; actions.append(generate, claim, refresh);
  section.append(heading, copy, list, actions, status); host.prepend(section);
  let busy = false, ready = false, retired = false;
  const controls = () => {
    section.setAttribute('aria-busy', String(busy));
    section.querySelectorAll('button').forEach(button => { button.disabled = busy || retired || !ready; });
    refresh.disabled = busy;
    if (retired) refresh.textContent = '刷新页面';
  };
  const runtime = pageRequests(owner, () => {
    retired = true; ready = false; busy = false;
    list.replaceChildren(); copy.textContent = '';
    formFeedback(status, '页面或登录状态已变化，请刷新页面后重试。', true); controls();
  });
  async function api(body?: Record<string, unknown>) {
    let token = '';
    if (body) {
      const session = object(await runtime.request('/api/v1/social/session'));
      if (session.authenticated !== true || session.id !== owner || typeof session.csrf_token !== 'string' || !session.csrf_token) {
        runtime.cancel(); runtime.assert();
      }
      token = text(session.csrf_token);
    }
    return parseReferrals(await runtime.request('/api/v1/social/referrals', body ? {
      method: 'POST', headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': token }, body: JSON.stringify(body),
    } : {}));
  }
  function render(data: ReturnType<typeof parseReferrals>) {
    copy.textContent = `已邀请 ${data.invited} 人。累计最多生成 ${data.max_codes} 个，每日最多 ${data.daily_codes} 个。${data.min_age_days ? `注册满 ${data.min_age_days} 天可生成。` : ''}${data.verified_email ? '需验证邮箱。' : ''}${data.verified_phone ? '需验证手机。' : ''}`;
    generate.hidden = !data.enabled;
    if (!data.enabled) copy.textContent = `邀请分享暂未开启，已有邀请 ${data.invited} 人。`;
    list.replaceChildren();
    for (const item of data.items) {
      const row = document.createElement('div'); row.className = 'account-referral-code';
      const input = document.createElement('input'); input.readOnly = true; input.value = item.url; input.setAttribute('aria-label', '邀请分享链接');
      const labels: Record<string, string> = { active: '可使用', disabled: '已停用', expired: '已过期', exhausted: '次数已用完', scheduled: '尚未生效' };
      const details = document.createElement('small'); details.textContent = `已使用 ${item.used} / ${item.max_uses || '不限'} 次 · ${labels[item.status] || '不可用'}${item.expires_at ? ' · ' + new Date(item.expires_at).toLocaleDateString() + ' 到期' : ''}`;
      const share = document.createElement('button'); share.type = 'button'; share.className = 'ui-button ui-button-secondary ui-button-small'; share.textContent = '复制链接';
      share.addEventListener('click', async () => {
        if (retired || busy || !ready) return;
        try { await navigator.clipboard.writeText(item.url); if (!retired) status.textContent = '邀请链接已复制。'; }
        catch { if (!retired) { input.select(); status.textContent = '请复制已选中的链接。'; } }
      });
      const toggle = document.createElement('button'); toggle.type = 'button'; toggle.className = share.className; toggle.textContent = item.enabled ? '停用' : '启用';
      toggle.addEventListener('click', () => { void mutate({ action: 'toggle', id: item.id, enabled: !item.enabled }); });
      row.append(input, details, share, toggle); list.append(row);
    }
  }
  async function load(body?: Record<string, unknown>) {
    if (busy || retired || body && !ready) return;
    busy = true; controls(); formFeedback(status, body ? '正在处理…' : '正在读取邀请…');
    try {
      const data = await api(body); runtime.assert(); render(data); ready = true;
      status.textContent = body?.action === 'claim' ? '已核对符合条件的奖励；未完成验证的邀请将在符合条件后发放。' : body ? '已更新。' : '已刷新邀请。';
    } catch (error) {
      ready = false;
      if (!retired) formFeedback(status, errorMessage(error) + ' 请刷新邀请核对后再操作。', true);
    } finally { busy = false; controls(); }
  }
  const mutate = (body: Record<string, unknown>) => load(body);
  generate.addEventListener('click', () => { void mutate({ action: 'generate' }); });
  claim.addEventListener('click', () => { void mutate({ action: 'claim' }); });
  refresh.addEventListener('click', () => { if (retired) location.reload(); else void load(); });
  void load();
}
