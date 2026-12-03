// These side effects run in dependency order when a homepage action needs the community UI.
// Compile them together so consumers share the same parser, request and DOM helpers.
import '../../shared/newpress-client-global';
import '../../shared/site-time-global';
import '../../shared/scroll';
import '../../shared/motion';
import '../../shared/chunnel';
import '../../shared/emoji-editor';
import '../../shared/emoji';
import '../../shared/interactions';
import '../../shared/engagement';
import './home-experience';
import '../../shared/currency-shared';
import './home-widgets';
