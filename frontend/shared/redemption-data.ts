import { boolean, date, identifier, record, string } from './ledger-data';
import { createSiteTime } from './site-time';

const siteTime = createSiteTime(() => document.documentElement.getAttribute('data-site-timezone'));

export const assetNames: Record<string, string> = { currency: '站内货币', experience: '经验', membership: '会员时长', title: '头衔', medal: '勋章', coupon: '商城优惠券' };
export const codeStates: Record<string, string> = { available: '可领取', exhausted: '已领完', expired: '已过期', disabled: '已停用' };
export function normalizeCode(value: string): string {
  const raw = value.replace(/[\s-]/g, '').toUpperCase();
  return /^[A-Z2-7]{24}$/.test(raw) ? raw : '';
}
export function redemptionRecord(value: unknown) {
  const row = record(value);
  const id = string(row.id), kind = string(row.kind), hint = string(row.hint), created = date(row.created_at);
  if (!/^redeem-np_[a-f0-9]{28}$/.test(id) || !Object.hasOwn(assetNames, kind) || !/^[A-Z2-7]{4}$/.test(hint) || !created) throw new Error('兑换记录未确认');
  return { id, title: string(row.title), reward: string(row.reward), kind, hint, user: identifier(row.user_id), created, pending: boolean(row.pending) };
}
export function codePreview(value: unknown, owner: string) {
  const row = record(value), kind = string(row.kind);
  if (!Object.hasOwn(assetNames, kind) || identifier(row.user_id) !== owner) throw new Error('兑换信息未确认，请重新核对');
  const claimed = boolean(row.claimed), pending = boolean(row.pending);
  if (claimed && pending) throw new Error('兑换状态未确认，请重新核对');
  return { title: string(row.title), reward: string(row.reward), kind, claimed, pending };
}
export function redemptionOutcome(value: unknown, owner: string, expectedID?: string) {
  const data = record(value), receipt = redemptionRecord(data.receipt);
  if (receipt.pending || receipt.user !== owner || expectedID !== undefined && receipt.id !== expectedID) throw new Error('到账结果暂未确认，可在兑换记录中重试');
  return { receipt, replayed: boolean(data.replayed) };
}
export function localDate(iso: string) {
  return siteTime.formatDateTime(iso);
}
