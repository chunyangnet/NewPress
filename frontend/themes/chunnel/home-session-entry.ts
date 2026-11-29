import { initHomeSession } from './home-session';

// Loaded separately so account synchronization does not block the first paint.
window.ChunnelHomeSession = initHomeSession;
