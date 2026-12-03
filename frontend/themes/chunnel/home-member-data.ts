export const memberFields = ['member-state', 'member-plan', 'member-description', 'membership-until', 'level', 'xp', 'level-next'];
export const checkInFields = ['checkin-amount', 'checkin-unit', 'checkin-label', 'checkin-meta', 'checkin-note'];

export interface MemberData {
  user_id: string;
  text: Record<string, string>;
  percent: number;
  check_in_disabled: boolean;
}

export function parseMember(value: unknown, owner: number): MemberData {
  const object = (value: unknown): value is Record<string, unknown> => !!value && typeof value === 'object' && !Array.isArray(value);
  // Matching the current safe integer owner also validates the decimal ID.
  // Reject foreign responses before inspecting any member display fields.
  if (!object(value) || !Number.isSafeInteger(owner) || owner <= 0 || value.user_id !== String(owner) ||
      !Number.isInteger(value.percent) || Number(value.percent) < 0 || Number(value.percent) > 100 ||
      typeof value.check_in_disabled !== 'boolean' || !object(value.text)) throw new Error();
  for (const key of [...memberFields, ...checkInFields]) {
    if (typeof value.text[key] !== 'string') throw new Error();
  }
  // The caller paints synchronously and never changes or retains the response.
  // All fields have been validated; rebuilding the same display object is unnecessary.
  return value as unknown as MemberData;
}
