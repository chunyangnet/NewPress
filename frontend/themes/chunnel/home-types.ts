import type { CookieSettings } from '../../shared/consent-types';

export type HomeLoad = (name: string | URL, ready?: () => unknown) => Promise<void>;
export interface HomeAPI { refreshFeed(): void; stop(): void }
export interface HomeMemberAPI { paint(data: unknown, owner: number): boolean; reset(): void }
type HomeSummary = Promise<Record<string, unknown> | null>;
export interface HomeSessionView {
  progressionOwner?: number;
  paint(value: Record<string, unknown>, current: () => boolean, unread?: HomeSummary, progression?: HomeSummary): Promise<void>;
}

declare global {
  interface Window {
    ChunnelHomeSearch?: (composing: boolean, dismissed: boolean) => void;
    ChunnelCookieSettings?: CookieSettings;
    ChunnelHome?: HomeAPI;
    ChunnelHomeSession?: (featuresReady: () => boolean) => HomeSessionView;
    ChunnelHomePreferences?: () => void;
    ChunnelHomeMember?: HomeMemberAPI;
    ChunnelHomeFeaturesReady?: boolean;
    ChunnelHomeFeedReady?: boolean;
  }
}
