import { experienceContext } from '../../shared/experience-context';
import { mountGuestPreferences } from '../../shared/guest-preferences';

// The homepage owns its feed; comments and publishing belong to other routes.
const deps = experienceContext();
if (deps) mountGuestPreferences(deps);
