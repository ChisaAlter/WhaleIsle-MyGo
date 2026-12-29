import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import {pathToFileURL} from 'node:url';
import {copyDesktopPackage} from './session-runtime-desktop-plugins.mjs';
import {adaptDshbot041, readDshbot041} from './session-runtime-dshbot.mjs';

test('dshbot selects the model before capture, preserving group lookup and webhook token checks', async () => {
  const model = `const groupMemberProfileForSession = id => id === 'member' ? {botId: 'b'} : undefined;
const botModelSelection = (bot, fallback) => bot.model ?? fallback();
export function registerBotModelPolicy(ctx, scope) {
  ctx.on('agent/request', () => { throw Error('late switch'); });
}`;
  const control = `export const routes = [{ path: '/dshbot' }, {
    path: '/dshbot-hook',
    handler: token => token === 'fixture' ? 202 : 403,
  }];`;
  const adapted = adaptDshbot041(model, control);
  const load = source => import('data:text/javascript;base64,' + Buffer.from(source).toString('base64'));
  const {registerBotModelPolicy} = await load(adapted['model-policy.js']);
  const {routes} = await load(adapted['control-plane.js']);
  assert.equal(routes[0].auth, undefined);
  assert.equal(routes[1].auth, 'anonymous');
  assert.equal(routes[1].handler('bad'), 403);
  assert.equal(routes[1].handler('fixture'), 202);
  const hooks = new Map();
  const bot = {id:'b',sessionId:'one',model:{provider:'a',model:'m'}};
  const fallback = {provider:'default',model:'default'};
  registerBotModelPolicy({on:(name,fn)=>hooks.set(name,fn),get:()=>({currentSelection:()=>fallback})},
    {get:()=>({items:[bot,{kind:'room',sessionId:'room'}]})});
  assert.equal(hooks.has('agent/request'), false);
  const choices = [];
  const agent = id => ({session:{id},model:{select:selection=>choices.push([id,selection])}});
  for (const id of ['one','member','ordinary','room']) hooks.get('agent/created')({agent:agent(id)});
  assert.deepEqual(choices, [['one',bot.model],['member',bot.model]]);
  delete bot.model;
  hooks.get('agent/status')({agent:agent('one'),status:'running'});
  assert.deepEqual(choices.at(-1), ['one',fallback]);
  assert.throws(()=>adaptDshbot041(model,control + control), /dshbot-hook/);
  assert.throws(()=>adaptDshbot041('',control), /registerBotModelPolicy/);
});

test('dshbot compatibility refuses unverified package bytes before modifying them', t => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'mygo-bot-compat-'));
  t.after(() => fs.rmSync(root,{recursive:true,force:true}));
  fs.mkdirSync(path.join(root,'lib'));
  const file = path.join(root,'lib/model-policy.js');
  fs.writeFileSync(file,'unverified');
  assert.throws(()=>readDshbot041(root), /model-policy.js/);
  assert.equal(fs.readFileSync(file,'utf8'),'unverified');
});

test('a package without files retains its implementation and relative imports', async () => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'mygo-plugin-copy-'));
  const source = path.join(root, 'source'), destination = path.join(root, 'staged');
  fs.mkdirSync(path.join(source, 'lib'), {recursive: true});
  fs.writeFileSync(path.join(source, 'package.json'), JSON.stringify({type:'module', main:'lib/index.js'}));
  fs.writeFileSync(path.join(source, 'lib/index.js'), "export {value} from './helper.js';");
  fs.writeFileSync(path.join(source, 'lib/helper.js'), 'export const value = 42;');
  copyDesktopPackage(source, destination);
  assert.equal((await import(pathToFileURL(path.join(destination, 'lib/index.js')))).value, 42);
});

test('an allowlist that omits its declared entry fails before swapping the installed plugin', () => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'mygo-plugin-entry-'));
  const source = path.join(root, 'source'), destination = path.join(root, 'prepared');
  fs.mkdirSync(source);
  fs.writeFileSync(path.join(source, 'package.json'), JSON.stringify({type:'module', main:'lib/index.js', files:[]}));
  assert.throws(() => copyDesktopPackage(source, destination), /ENOENT|Missing staged plugin entry/);
});
