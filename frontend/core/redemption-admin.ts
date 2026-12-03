import { create } from '../shared/newpress-client';
import { date, failure, identifier, list, node, nonce, number, record, string } from '../shared/ledger-data';
import { assetNames, codeStates, localDate, normalizeCode, redemptionRecord } from '../shared/redemption-data';
import { message } from '../shared/redemption-feedback';
import { required } from './ledger-admin-dom';

function readOption(raw: unknown) {
  const r = record(raw), kind = string(r.kind);
  if (!Object.hasOwn(assetNames, kind)) throw new Error('无法识别兑换资产');
  return { kind, key: string(r.key), name: string(r.name), precision: number(r.precision, 0, 6), maximum: string(r.maximum) };
}
function readCode(raw: unknown) {
  const r = record(raw), id = string(r.id), hint = string(r.hint), status = string(r.status);
  if (!/^[a-f0-9]{64}$/.test(id) || !/^[A-Z2-7]{4}$/.test(hint) || !Object.hasOwn(codeStates, status)) throw new Error('兑换码记录未确认');
  return { id, hint, status, title: string(r.title), reward: string(r.reward), used: number(r.used), limit: number(r.limit, 1), expires: date(r.expires_at), created: date(r.created_at), issuer: identifier(r.issuer) };
}
function setup(root: HTMLElement) {
  if (root.dataset.readOnly === 'true') return;
  const $ = <T extends HTMLElement>(selector: string) => required<T>(root, selector);
  const form = $<HTMLFormElement>('[data-issue]'), fields = form.querySelector('fieldset')!;
  const choice = form.querySelector('select')!, amount = form.querySelector<HTMLInputElement>('[name=amount]')!;
  const raw = $<HTMLTextAreaElement>('[data-raw-codes]'), issued = $('[data-issued]');
  const issueStatus = $('[data-issue-status]'), listStatus = $('[data-list-status]');
  const createButton = $<HTMLButtonElement>('[data-create]'), reload = $<HTMLButtonElement>('[data-reload]');
  for (const status of [issueStatus, listStatus]) status.setAttribute('aria-atomic', 'true');
  const client = create({ session: () => ({ authenticated: true, csrf_token: root.dataset.csrf }) });
  const endpoint = '/api/v1/admin/redemptions';
  let options: ReturnType<typeof readOption>[] = [], page = 1, query = '', status = '', revision = 0, sending = false;
  let batch = nonce(), previousPayload = '';
  function configureAmount() {
    const asset = options[choice.selectedIndex]; if (!asset) return;
    const fixed = ['title', 'medal', 'coupon'].includes(asset.kind);
    amount.readOnly = fixed; if (fixed) amount.value = '1';
    $('[data-amount-label]').textContent = asset.kind === 'membership' ? '会员天数' : '到账数量';
    $('[data-amount-help]').textContent = fixed ? (asset.kind === 'title' ? '发放一个长期头衔，将替换当前头衔。' : asset.kind === 'medal' ? '发放一枚长期勋章。' : '发放一张优惠券，沿用原券的领取条件。') : `最高 ${asset.maximum}${asset.kind === 'membership' ? ' 天，可续期同方案' : asset.precision ? `，支持 ${asset.precision} 位小数` : '，请输入整数'}。`;
  }
  function fillOptions(next: typeof options) {
    const selected = choice.value;
    options = next;
    choice.replaceChildren(...options.map(a => new Option(`${assetNames[a.kind]} · ${a.name}${a.kind === 'currency' ? ` (${a.key})` : ''}`, `${a.kind}:${a.key}`)));
    if (options.some(a => `${a.kind}:${a.key}` === selected)) choice.value = selected;
    if (!options.length) choice.add(new Option('暂无可发放资产', ''));
    fields.disabled = sending || !options.length; configureAmount();
  }
  function showCode(code: ReturnType<typeof readCode>) {
    const row = node('article', 'rdm-row'), body = node('div'), controls = node('div', 'rdm-row-actions');
    const expires = !code.expires.startsWith('0001-');
    body.append(node('strong', '', code.title), node('p', '', code.reward), node('small', '', `尾号 ${code.hint} · 已占 ${code.used}/${code.limit} · ${expires ? localDate(code.expires) + ' 到期' : '长期有效'}`));
    const state = node('span', 'rdm-state', codeStates[code.status]); state.dataset.state = code.status;
    controls.append(state);
    if (code.status === 'available') {
      const stop = node('button', 'admin-button admin-button-secondary', '停用'); stop.type = 'button';
      stop.addEventListener('click', async () => {
        if (!window.confirm(`停用「${code.title}」尾号 ${code.hint} 的兑换码？`)) return;
        stop.disabled = true; stop.dataset.busy = 'true'; stop.textContent = '停用中…';
        try { const reply = await client.request(`${endpoint}/${code.id}/disable`, { method: 'POST', body: {} }); if (reply.disabled !== true) throw new Error('停用结果未确认'); await load(); }
        catch (err) { message(listStatus, failure(err).message, 'error'); stop.disabled = false; }
        finally { stop.removeAttribute('data-busy'); stop.textContent = '停用'; }
      }); controls.append(stop);
    }
    row.append(body, controls); return row;
  }
  async function load() {
    const seq = ++revision;
    reload.disabled = true; reload.dataset.busy = 'true';
    $('[data-code-list]').setAttribute('aria-busy', 'true'); $('[data-claim-list]').setAttribute('aria-busy', 'true');
    message(listStatus, '正在读取发放记录…', 'loading');
    try {
      const data = await client.request(`${endpoint}?${new URLSearchParams({ page: String(page), q: query, status })}`);
      if (seq !== revision) return;
      const next = list(data.options, readOption), codes = list(data.codes, readCode), history = list(data.history, redemptionRecord);
      page = number(data.page, 1); const pages = number(data.pages, 1), total = number(data.total);
      fillOptions(next);
      $('[data-code-list]').replaceChildren(...(codes.length ? codes.map(showCode) : [node('p', 'rdm-empty', query || status ? '没有匹配的兑换码。' : '还没有发放兑换码。')]));
      $('[data-claim-list]').replaceChildren(...(history.length ? history.map(r => {
        const el = node('article', 'rdm-row'), info = node('div');
        info.append(node('strong', '', r.title), node('p', '', r.reward), node('small', '', `账户 #${r.user} · 尾号 ${r.hint} · ${localDate(r.created)}`));
        el.append(info, node('span', 'rdm-state', r.pending ? '等待到账' : '已到账')); return el;
      }) : [node('p', 'rdm-empty', '还没有领取记录。')]));
      $('.rdm-pages').hidden = pages < 2; $('[data-page]').textContent = `${page} / ${pages}`;
      $<HTMLButtonElement>('[data-next]').disabled = page >= pages; $<HTMLButtonElement>('[data-prev]').disabled = page <= 1;
      message(listStatus, `共 ${total} 张兑换码。`);
      if (!next.length) message(issueStatus, '请先在虚拟币、成长与会员、互动与身份或商城中启用一项资产。');
    } catch (err) { if (seq === revision) message(listStatus, failure(err).message, 'error'); }
    finally {
      if (seq === revision) {
        reload.disabled = false; reload.removeAttribute('data-busy');
        $('[data-code-list]').removeAttribute('aria-busy'); $('[data-claim-list]').removeAttribute('aria-busy');
      }
    }
  }
  form.addEventListener('submit', async e => {
    e.preventDefault(); if (sending) return;
    if (!issued.hidden) { message(issueStatus, '请先保存并收起上一批兑换码。'); raw.focus(); return; }
    const a = options[choice.selectedIndex]; if (!a) return;
    const data = new FormData(form);
    const payload = { title: String(data.get('title')).trim(), kind: a.kind, key: a.key, amount: amount.value.trim(), count: Number(data.get('count')), limit: Number(data.get('limit')), valid_days: Number(data.get('valid_days')) };
    const signature = JSON.stringify(payload);
    if (previousPayload !== signature) { batch = nonce(); previousPayload = signature; }
    sending = true; fields.disabled = true; form.setAttribute('aria-busy', 'true');
    createButton.dataset.busy = 'true'; createButton.textContent = '生成中…'; message(issueStatus, '正在生成兑换码…', 'loading');
    try {
      const response = await client.request(endpoint, { method: 'POST', body: { ...payload, request_id: batch } });
      const codes = list(response.codes, string);
      if (codes.length !== payload.count || codes.some(c => !normalizeCode(c))) throw new Error('本批生成结果未确认，请刷新发放记录核对。');
      previousPayload = ''; raw.value = codes.join('\n'); issued.hidden = false; raw.focus();
      page = 1; query = status = ''; $<HTMLInputElement>('[name=q]').value = ''; $<HTMLSelectElement>('[name=status]').value = '';
      message(issueStatus, `已生成 ${codes.length} 张兑换码，请先复制或下载保存。`, 'success'); await load();
    } catch (err) {
      const error = failure(err); message(issueStatus, error.message, 'error');
      if (error.code === 'redemption.batch_issued') { previousPayload = ''; await load(); }
    } finally {
      sending = false; fields.disabled = !options.length; form.removeAttribute('aria-busy');
      createButton.removeAttribute('data-busy'); createButton.textContent = '生成兑换码';
    }
  });
  choice.addEventListener('change', configureAmount);
  $('[data-dismiss]').addEventListener('click', () => { raw.value = ''; issued.hidden = true; message(issueStatus, '已清除本批完整码，可继续生成。'); $<HTMLButtonElement>('[data-create]').focus(); });
  $('[data-copy]').addEventListener('click', async () => {
    try { await navigator.clipboard.writeText(raw.value); message(issueStatus, '本批兑换码已复制。', 'success'); }
    catch { raw.focus(); raw.select(); message(issueStatus, '已选中整批兑换码，可手动复制。'); }
  });
  $('[data-download]').addEventListener('click', () => {
    if (issued.hidden || !raw.value) return;
    const url = URL.createObjectURL(new Blob([raw.value + '\n'], { type: 'text/plain;charset=utf-8' }));
    const link = node('a'); link.href = url; link.download = '兑换码.txt';
    document.body.append(link); link.click(); link.remove();
    window.setTimeout(() => URL.revokeObjectURL(url), 1000);
    message(issueStatus, '已开始下载本批兑换码，请确认文件保存成功后再收起。', 'success');
  });
  $('[data-reload]').addEventListener('click', load);
  $('[data-next]').addEventListener('click', () => { page++; void load(); });
  $('[data-prev]').addEventListener('click', () => { page = Math.max(1, page - 1); void load(); });
  function applyFilter() {
    query = $<HTMLInputElement>('[name=q]').value.trim();
    status = $<HTMLSelectElement>('[name=status]').value;
    page = 1;
    void load();
  }
  $('[data-filter]').addEventListener('submit', e => { e.preventDefault(); applyFilter(); });
  $('[name=status]').addEventListener('change', applyFilter);
  window.addEventListener('pagehide', () => { raw.value = ''; issued.hidden = true; revision++; client.cancel(); });
  window.addEventListener('pageshow', e => { if (e.persisted) location.reload(); });
  void load();
}
const root = document.querySelector<HTMLElement>('[data-redemption-admin]');
if (root) setup(root);
