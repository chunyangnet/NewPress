// Reproducible browser acceptance using disposable Go fixtures, never a live DB.
import {spawn,execFile} from 'node:child_process';
import {createWriteStream} from 'node:fs';
import {mkdir, readFile, writeFile} from 'node:fs/promises';
import {resolve, dirname} from 'node:path';
import {fileURLToPath} from 'node:url';

const root = resolve(dirname(fileURLToPath(import.meta.url)), '..');
const [suite, destination, browser] = process.argv.slice(2);
const configs = {
  features: {fixture:'TestFeatureControlsBrowserFixture', environment:'NEWPRESS_FEATURE_BROWSER_FIXTURE', flags:{NEWPRESS_HOME_BROWSER:'1',NEWPRESS_INTERACTION_BROWSER:'1',NEWPRESS_EXPERIENCE_BROWSER:'1',NEWPRESS_WALLET_BROWSER:'1'},
    scripts:['verify_public_foundations_browser','verify_account_browser','verify_interactions_browser','verify_experience_browser','verify_wallet_browser']},
  account: {fixture:'TestFeatureControlsBrowserFixture', environment:'NEWPRESS_FEATURE_BROWSER_FIXTURE', flags:{NEWPRESS_HOME_BROWSER:'1'},scripts:['verify_account_browser']},
  components: {fixture:'TestPublicComponentsBrowserFixture', environment:'NEWPRESS_PUBLIC_COMPONENTS_BROWSER_DIR', flags:{NEWPRESS_PUBLIC_COMPONENTS_BROWSER:'1'},
    scripts:['verify_public_components_browser'], stop:'request'},
  forms: {fixture:'TestFormsBrowserFixture', environment:'NEWPRESS_FORMS_BROWSER_FIXTURE', flags:{},scripts:['verify_forms_browser']},
  admin: {fixture:'TestAdminResourcesBrowserFixture', environment:'NEWPRESS_ADMIN_RESOURCES_BROWSER_DIR', flags:{NEWPRESS_ADMIN_RESOURCES_BROWSER:'1',NEWPRESS_ADMIN_BUSINESS_BROWSER:'1',NEWPRESS_ADMIN_LAYOUT_BROWSER:'1',NEWPRESS_ADMIN_NAVIGATION_BROWSER:'1',NEWPRESS_ADMIN_COMPOSER_BROWSER:'1',NEWPRESS_EDITOR_WORKSPACE_BROWSER:'1'},
    scripts:['verify_admin_workbench_browser','verify_admin_business_browser','verify_editor_workspace_browser'], stop:'request'},
  editor: {fixture:'TestAdminResourcesBrowserFixture', environment:'NEWPRESS_ADMIN_RESOURCES_BROWSER_DIR', flags:{NEWPRESS_ADMIN_RESOURCES_BROWSER:'1',NEWPRESS_EDITOR_WORKSPACE_BROWSER:'1'},
    scripts:['verify_editor_workspace_browser'], stop:'request'},
  payments: {fixture:'TestPaymentsBrowserFixture',environment:'NEWPRESS_PAYMENTS_BROWSER_FIXTURE',flags:{},scripts:['verify_payments_browser']},
  'shop-storefront': {fixture:'TestShopStorefrontBrowserFixture',environment:'NEWPRESS_SHOP_STOREFRONT_BROWSER_FIXTURE',flags:{},scripts:[['verify_shop_storefront_browser','all','generated']]},
  'shop-admin': {fixture:'TestShopAdminBrowserFixture',environment:'NEWPRESS_SHOP_ADMIN_BROWSER_FIXTURE',flags:{},scripts:[['verify_shop_admin_browser','all','generated']]},
  'shop-services': {fixture:'TestShopServicesBrowserFixture',environment:'NEWPRESS_SHOP_SERVICES_BROWSER_FIXTURE',flags:{},scripts:['verify_shop_services_browser']},
  resources: {fixture:'TestResourcesMigrationBrowserFixture',environment:'NEWPRESS_RESOURCE_MIGRATION_BROWSER_DIR',flags:{NEWPRESS_RESOURCE_MIGRATION_BROWSER:'1'},scripts:['verify_resources_browser'],stop:'request'},
  plugins: {fixture:'TestPluginsBrowserFixture',environment:'NEWPRESS_PLUGINS_BROWSER_FIXTURE',flags:{},scripts:[['verify_plugins_browser','all','generated']]},
  'storage-import': {fixture:'TestStorageImportMigrationBrowserFixture',environment:'NEWPRESS_STORAGE_IMPORT_BROWSER_FIXTURE',flags:{},scripts:[['verify_storage_import_browser','all','generated']]},
  updates: {fixture:'TestUpdatesMigrationBrowserFixture',environment:'NEWPRESS_UPDATES_BROWSER_FIXTURE',flags:{},scripts:[['verify_updates_browser','all','generated']]},
  'ai-admin': {fixture:'TestAIAdminBrowserFixture',environment:'NEWPRESS_AI_ADMIN_BROWSER_FIXTURE',flags:{},scripts:[['verify_ai_admin_browser','all','generated']]},
  'ai-writing': {fixture:'TestAIWritingBrowserFixture',environment:'NEWPRESS_AI_WRITING_BROWSER_FIXTURE',flags:{},scripts:[['verify_ai_writing_browser','all','generated']]},
  'account-admin': {fixture:'TestAccountAdminBrowserFixture',environment:'NEWPRESS_ACCOUNT_ADMIN_BROWSER_FIXTURE',flags:{},scripts:[['verify_account_admin_browser','all','generated']]},
  'ledger-admin': {fixture:'TestLedgerAdminBrowserFixture',environment:'NEWPRESS_LEDGER_ADMIN_BROWSER_FIXTURE',flags:{},scripts:[['verify_ledger_admin_browser','all','generated']]},
  wechat: {fixture:'TestWeChatBrowserFixture',environment:'NEWPRESS_WECHAT_BROWSER_FIXTURE',flags:{},scripts:[['verify_wechat_browser','all','generated']]},
  cdn: {fixture:'TestCDNMigrationBrowserFixture',environment:'NEWPRESS_CDN_BROWSER_FIXTURE',flags:{},scripts:[['verify_cdn_browser','all','generated']]},
  collections: {fixture:'TestCollectionsBrowserFixture',environment:'NEWPRESS_COLLECTIONS_BROWSER_FIXTURE',flags:{},scripts:[['verify_collections_browser','all','generated']]},
  publishing: {fixture:'TestPublishingMigrationBrowserFixture',environment:'NEWPRESS_PUBLISHING_MIGRATION_BROWSER_DIR',flags:{NEWPRESS_PUBLISHING_MIGRATION_BROWSER:'1'},scripts:['verify_publishing_browser'],stop:'request'},
  recognition: {fixture:'TestRecognitionMigrationBrowserFixture',environment:'NEWPRESS_RECOGNITION_MIGRATION_BROWSER_DIR',flags:{NEWPRESS_RECOGNITION_MIGRATION_BROWSER:'1'},scripts:['verify_recognition_migration_browser'],stop:'request'},
  'final-scripts': {fixture:'TestFinalScriptsBrowserFixture',environment:'NEWPRESS_FINAL_SCRIPTS_BROWSER_DIR',flags:{NEWPRESS_FINAL_SCRIPTS_BROWSER:'1'},scripts:['verify_final_scripts_browser'],stop:'request'},
  analytics: {fixture:'TestAnalyticsBrowserFixture',environment:'NEWPRESS_ANALYTICS_BROWSER_DIR',flags:{},scripts:[['verify_analytics_browser','chromium']],stop:'request'},
};
configs['editor-tools'] = {...configs.editor,scripts:['verify_media_picker_browser','verify_media_loading_browser','verify_editor_tools_browser']};
configs['editor-loading'] = {...configs.editor,scripts:['verify_editor_loading_browser','verify_editor_script_retry_browser','verify_editor_emoji_loading_browser','verify_component_loading_browser']};
configs['admin-controls'] = {...configs.admin,scripts:['verify_navigation_browser','verify_composer_browser']};
configs['dashboard-status'] = {...configs.admin,scripts:['verify_dashboard_status_browser']};
configs['admin-layout'] = {...configs.admin,flags:{...configs.admin.flags,NEWPRESS_EDITOR_WORKSPACE_BROWSER:'0'},scripts:['verify_layout_browser']};
configs.explore = {...configs.features,scripts:[['verify_explore_browser','all','generated']]};
configs.experience = {...configs.features,scripts:['verify_experience_browser']};
configs['experience-source'] = {...configs.features,scripts:[['verify_experience_browser','all','typescript']]};
configs.home = {...configs.features,scripts:['verify_home_browser']};
configs['home-source'] = {...configs.features,scripts:[['verify_home_browser','all','typescript']]};
configs['home-wallet'] = {...configs.features,scripts:['verify_wallet_browser']};
configs['home-wallet-source'] = {...configs.features,scripts:[['verify_wallet_browser','all','typescript']]};
configs['home-renewed'] = {...configs.features,flags:{...configs.features.flags,NEWPRESS_RENEWED_BROWSER:'1'},scripts:['verify_home_renewed_browser']};
configs['home-foundations'] = {...configs.features,scripts:['verify_public_foundations_browser']};
configs['home-search-loading'] = {...configs.features,scripts:['verify_home_search_loading_browser']};
const homeStyleFlags = {...configs.features.flags,NEWPRESS_HOME_READING_BROWSER:'1',NEWPRESS_HOME_PALETTE_BROWSER:'1'};
configs['home-styles'] = {...configs.features,flags:homeStyleFlags,scripts:['verify_home_budget_styles_browser']};
configs['home-nojs'] = {...configs.features,flags:homeStyleFlags,scripts:['verify_home_budget_nojs_browser']};
configs['home-startup'] = {...configs.features,scripts:['verify_home_startup_resources_browser']};
configs['home-performance'] = {...configs.features,scripts:[['verify_home_performance_browser','chromium']]};
configs['home-motion'] = {...configs.features,scripts:['verify_reduced_motion_browser']};
configs['home-consent'] = {...configs.features,scripts:['verify_home_consent_browser']};
configs['cookie-layout'] = {...configs.features,scripts:['verify_cookie_layout_browser']};
configs['home-interactions'] = {...configs.features,scripts:['verify_interactions_browser']};
const variantFirst = new Set(['verify_public_components_browser','verify_editor_workspace_browser','verify_media_loading_browser','verify_resources_browser','verify_publishing_browser','verify_recognition_migration_browser','verify_final_scripts_browser','verify_editor_loading_browser','verify_editor_script_retry_browser','verify_editor_emoji_loading_browser']);
for (const theme of ['chunnel','docshub','nexora']) {
  const fixture = {fixture:'TestThemeSiteBrowserFixture',environment:'NEWPRESS_THEME_SITE_BROWSER_DIR',flags:{NEWPRESS_THEME_SITE_THEME:theme}};
  configs['theme-'+theme] = {...fixture,scripts:[['verify_theme_site_browser','chromium'],'verify_theme_interaction_browser','verify_public_dialogs_browser']};
  configs['theme-motion-'+theme] = {...fixture,scripts:['verify_theme_interaction_browser']};
  configs['theme-dialogs-'+theme] = {...fixture,scripts:['verify_public_dialogs_browser']};
}
configs['routes-chunnel'] = {...configs['theme-chunnel'], scripts:['verify_theme_site_browser']};
const config = configs[suite];
if (!config || !destination || browser && !['chromium','firefox','webkit'].includes(browser)) throw Error('Usage: node scripts/run_frontend_flow_audit.mjs <'+Object.keys(configs).join('|')+'> <new-evidence-directory> [chromium|firefox|webkit]');
const directory = resolve(destination);
await mkdir(directory, {recursive:true});
try {await readFile(resolve(directory, 'fixture.json'));throw Error('Use a fresh evidence directory; fixture ownership cannot be reused.');} catch (error) {if (error.code !== 'ENOENT') throw error;}
const runs = [];
const start = (command, args, name, env = process.env) => {
  const log = createWriteStream(resolve(directory, name+'.log'));
  const process = spawn(command, args, {cwd:root,env,windowsHide:true,stdio:['ignore','pipe','pipe']});
  process.stdout.pipe(log, {end:false}); process.stderr.pipe(log, {end:false});
  let closed = false;
  const done = new Promise((resolve,reject) => {process.once('error', reject);process.once('close', code => {closed=true;log.end();resolve(code);});});
  return {process,done,closed:() => closed};
};
const terminate = async job => {
  if (job.closed()) return;
  if (process.platform === 'win32') {
    // go.exe may delegate to a downloaded toolchain. Stop this owned process
    // tree so a startup timeout cannot leave the fixture running unobserved.
    await new Promise(resolve => {
      const killer = spawn('taskkill', ['/PID',String(job.process.pid),'/T','/F'], {windowsHide:true,stdio:'ignore'});
      killer.once('close',resolve);killer.once('error',resolve);
    });
  } else job.process.kill();
};
// Invoke the selected toolchain directly. On Windows the auto-switching go
// launcher otherwise adds another process between the runner and the fixture.
const goRoot = await new Promise((resolve,reject) => execFile('go',['env','GOROOT'],{cwd:root,windowsHide:true},(error,stdout) => error ? reject(error) : resolve(stdout.trim())));
const goExecutable = resolve(goRoot,'bin',process.platform === 'win32' ? 'go.exe' : 'go');
// Every acceptance owns a live fixture and fresh evidence. Disable result
// caching, including Go's post-test hashing of all assets read by the server.
const server = start(goExecutable, ['test','./internal/httpserver','-run','^'+config.fixture+'$','-count=1','-v','-timeout','30m'], 'fixture', {...process.env,GOTOOLCHAIN:'local',...config.flags,[config.environment]:directory});
let fixture;
try {
  const deadline = Date.now()+300000;
  while (!fixture) {
    try {fixture=JSON.parse(await readFile(resolve(directory,'fixture.json'),'utf8'));}
    catch (error) {if (!['ENOENT'].includes(error.code)) throw error;}
    if (fixture) break;
    if (server.closed() || Date.now()>deadline) throw Error('Fixture did not start; inspect fixture.log.');
    await new Promise(resolve => setTimeout(resolve,100));
  }
  for (const script of config.scripts) {
    const [name,...preset] = Array.isArray(script) ? script : [script];
    const args = [resolve(root,'scripts',name+'.mjs'),directory];
    if (variantFirst.has(name)) args.push('generated',...(browser?[browser]:[]));
    else if (preset[0] === 'all') args.push(browser||'all',...preset.slice(1));
    else if (preset.length && !browser) args.push(...preset);
    else if (browser) args.push(browser);
    const started=Date.now(), code=await start(process.execPath,args,name).done;
    runs.push({script:name,browser:browser||preset[0]||'chromium,firefox,webkit',code,duration_ms:Date.now()-started});
    console.log(`${suite}: ${name} ${code===0?'passed':'FAILED; inspect '+name+'.log'}`);
  }
} finally {
  if (fixture) {
    if (config.stop === 'request') {
      const origin = fixture.base || fixture.url;
      const login = await fetch(new URL(fixture.login,origin), {redirect:'manual'});
      const cookie = login.headers.getSetCookie().map(value => value.split(';')[0]).join('; ');
      const response = await fetch(new URL(fixture.stop,origin), {method:'POST',headers:{cookie}});
      if (response.status !== 204) throw Error('Fixture stop was not acknowledged: '+response.status);
    } else await writeFile(resolve(directory,'stop'), 'Browser audit finished.\n');
    let shutdownTimedOut = false;
    const timeout=setTimeout(() => {shutdownTimedOut=true;void terminate(server);},60000);
    const code=await server.done;clearTimeout(timeout);
    runs.push({fixture:config.fixture,code,shutdown_timed_out:shutdownTimedOut});
  } else {
    await terminate(server);
    runs.push({fixture:config.fixture,code:await server.done,startup_failed:true});
  }
  await writeFile(resolve(directory,'flow-audit.json'),JSON.stringify({suite,runs},null,2)+'\n');
}
if (runs.some(run => run.code !== 0 || run.startup_failed)) process.exitCode=1;
