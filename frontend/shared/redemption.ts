import type {} from './account-types';
import type { ClientSession } from './newpress-client';
import { failure, list, node } from './ledger-data';
import { codePreview, localDate, normalizeCode, redemptionOutcome, redemptionRecord } from './redemption-data';
import { message } from './redemption-feedback';

function init(root: HTMLElement) {
  const services = window.ChunnelInteractions;
  if (!services) return;
  const form = root.querySelector<HTMLFormElement>('[data-redeem-form]')!;
  const input = form.querySelector('input')!, submit = form.querySelector('button')!;
  const guest = root.querySelector<HTMLElement>('[data-redeem-guest]')!;
  const result = root.querySelector<HTMLElement>('[data-redeem-result]')!;
  const retry = root.querySelector<HTMLButtonElement>('[data-redeem-retry]')!;
  const details = root.querySelector<HTMLDetailsElement>('[data-redeem-history]')!;
  const records = root.querySelector<HTMLElement>('[data-redeem-records]')!;
  const endpoint = '/api/v1/social/redemptions';
  let owner = '', token = '', generation = 0, read = 0, busy = false;
  let prepared = '', submitLabel = '核对兑换码', busyLabel = '';
  let busyButton: HTMLButtonElement | undefined;
  result.setAttribute('aria-atomic', 'true');
  function setSubmitLabel(text: string) { submitLabel = text; if (!busy) submit.textContent = text; }
  function clearPreview() { prepared = ''; setSubmitLabel('核对兑换码'); }
  function setBusy(value: boolean, label = '', button = submit) {
    if (busyButton) { busyButton.removeAttribute('data-busy'); busyButton.textContent = busyLabel; busyButton = undefined; }
    busy = value; submit.disabled = !owner || busy; input.readOnly = busy;
    if (busy) {
      busyButton = button; busyLabel = button.textContent || '';
      button.textContent = label; button.dataset.busy = 'true';
    } else submit.textContent = submitLabel;
    if (busy) form.setAttribute('aria-busy', 'true'); else form.removeAttribute('aria-busy');
    records.querySelectorAll<HTMLButtonElement>('[data-redeem-settle]').forEach(button => { button.disabled = busy; });
  }
  function reset() {
    setBusy(false); clearPreview(); input.disabled = true;
    generation++; read++; busy = false; submit.disabled = true;
    form.removeAttribute('aria-busy'); input.readOnly = false; input.value = ''; input.removeAttribute('aria-invalid');
    message(result, ''); records.replaceChildren(); records.removeAttribute('aria-busy'); details.open = false; details.hidden = true; retry.hidden = true;
  }
  function identity(session: ClientSession) {
    const next = session.authenticated && session.id && session.csrf_token ? String(session.id) : '';
    if (next !== owner || session.csrf_token !== token) reset();
    owner = next; token = session.csrf_token || '';
    input.disabled = !owner; form.hidden = !owner; guest.hidden = !!owner; details.hidden = !owner; submit.disabled = !owner || busy;
    retry.hidden = true;
  }
  async function connect() {
    const version = generation;
    try { const session = await services!.getSession(true); if (version === generation) identity(session); }
    catch (err) { if (version === generation) { message(result, failure(err).message, 'error'); retry.hidden = false; } }
  }
  async function loadHistory() {
    if (!details.open || !owner) return;
    const version = generation, seq = ++read;
    const notice = node('p', 'redeem-history-status'); notice.setAttribute('role', 'status');
    message(notice, '正在读取兑换记录…', 'loading');
    records.replaceChildren(notice); records.setAttribute('aria-busy', 'true');
    try {
      const data = await services!.api(endpoint);
      if (version !== generation || seq !== read) return;
      const rows = list(data.history, redemptionRecord);
      if (rows.some(row => row.user !== owner)) throw new Error('账户已变化，请刷新页面');
      if (!rows.length) { message(notice, '还没有兑换记录。'); return; }
      const entries = node('ul', 'redeem-entries');
      for (const row of rows) {
        const item = node('li');
        const label = node('div'), detail = node('div');
        label.append(node('strong', '', row.title), node('small', '', `${localDate(row.created)} · 尾号 ${row.hint}`));
        detail.append(node('strong', '', row.reward), node('small', '', row.pending ? '等待到账' : '已到账'));
        if (row.pending) {
          const settle = node('button', 'redeem-retry', '确认到账'); settle.type = 'button';
          settle.dataset.redeemSettle = row.id; settle.disabled = busy;
          settle.setAttribute('aria-label', `确认到账：${row.title}（尾号 ${row.hint}）`);
          settle.addEventListener('click', () => { void retryReceipt(row.id, settle); });
          detail.append(settle);
        }
        item.append(label, detail); entries.append(item);
      }
      records.replaceChildren(entries);
    } catch (err) { if (version === generation && seq === read) message(notice, failure(err).message + ' 重新展开可刷新。', 'error'); }
    finally { if (version === generation && seq === read) records.removeAttribute('aria-busy'); }
  }
  async function retryReceipt(id: string, button: HTMLButtonElement) {
    if (!owner || busy) return;
    const version = generation;
    setBusy(true, '确认中…', button); message(result, '正在确认原领取结果…', 'loading');
    try {
      const data = await services!.api(`${endpoint}/${id}/retry`, { method: 'POST', body: {} });
      if (version !== generation) return;
      const { receipt } = redemptionOutcome(data, owner, id);
      clearPreview(); message(result, `已到账 · ${receipt.reward}`, 'success'); void loadHistory();
    } catch (err) {
      if (version !== generation) return;
      const error = failure(err);
      if (error.code?.startsWith('auth.')) { identity({ authenticated: false }); void connect(); return; }
      message(result, error.message, 'error'); void loadHistory();
    } finally {
      if (version === generation) setBusy(false);
    }
  }
  form.addEventListener('submit', async event => {
    event.preventDefault(); if (!owner || busy) return;
    const code = normalizeCode(input.value);
    if (!code) { input.setAttribute('aria-invalid', 'true'); message(result, '请输入完整的 24 位兑换码，可保留连字符。', 'error'); input.focus(); return; }
    const version = generation;
    setBusy(true, prepared === code ? '确认中…' : '核对中…');
    message(result, prepared === code ? '正在确认领取结果，请稍候…' : '正在核对兑换码…', 'loading');
    try {
      if (prepared !== code) {
        const data = await services.api(`${endpoint}/preview`, { method: 'POST', body: { code } });
        if (version !== generation) return;
        const preview = codePreview(data, owner);
        if (preview.claimed) {
          form.reset(); clearPreview(); input.removeAttribute('aria-invalid'); message(result, `此前已领取 · ${preview.reward}`, 'success'); void loadHistory();
        } else {
          prepared = code; setSubmitLabel(preview.pending ? '确认到账' : '确认领取');
          const terms = preview.kind === 'title' ? '。领取后将使用这项头衔，替换已有头衔。' : '';
          message(result, preview.pending ? `${preview.title} · ${preview.reward} · 已提交领取，继续确认到账不会重复发放。` : `${preview.title} · 可领取 ${preview.reward}${terms}`, 'preview');
        }
        return;
      }
      const data = await services.api(endpoint, { method: 'POST', body: { code } });
      if (version !== generation) return;
      const { receipt, replayed } = redemptionOutcome(data, owner);
      message(result, `${replayed ? '此前已领取' : '已到账'} · ${receipt.reward}`, 'success');
      form.reset(); clearPreview(); input.removeAttribute('aria-invalid'); void loadHistory();
    } catch (err) {
      if (version !== generation) return;
      const error = failure(err);
      if (error.code?.startsWith('auth.')) { identity({authenticated: false}); void connect(); return; }
      if (error.code === 'redemption.unavailable') clearPreview();
      input.setAttribute('aria-invalid', String(error.code === 'redemption.unavailable'));
      message(result, error.message, 'error');
    } finally {
      if (version === generation) setBusy(false);
    }
  });
  input.addEventListener('input', () => { clearPreview(); input.removeAttribute('aria-invalid'); message(result, ''); });
  details.addEventListener('toggle', () => { if (details.open) void loadHistory(); });
  retry.addEventListener('click', connect);
  document.addEventListener('chunnel:session', event => identity(event.detail));
  window.addEventListener('pagehide', () => { reset(); owner = token = ''; form.hidden = true; guest.hidden = true; });
  window.addEventListener('pageshow', event => { if (event.persisted) void connect(); });
  const initial = generation;
  void services.getSession().then(session => { if (generation === initial) identity(session); }).catch(err => {
    if (generation === initial) { message(result, failure(err).message, 'error'); retry.hidden = false; }
  });
}
function start() { const root = document.querySelector<HTMLElement>('[data-redemption]'); if (root) init(root); }
if (document.readyState === 'loading' || !window.ChunnelInteractions) document.addEventListener('DOMContentLoaded', start, { once: true }); else start();
