// Loaded before the CLI so registrations carry the actual Cordis callback,
// not a tool-supplied name, description or provenance field.
import path from 'node:path';
import {pathToFileURL} from 'node:url';
import {existsSync,realpathSync} from 'node:fs';

const origins=new WeakMap(),callbacks=new Map(),authorized=new WeakMap(),consumed=new WeakSet();
let gate,acpRejector;

export function registerKnownToolCallback(callback,source){
  if(typeof callback==='function'&&source)callbacks.set(callback,source);
}

export function installRuntimeProvenance(proto,pipeline=proto){
  const method=pipeline===proto?'dispatchScheduledExecution':'dispatch';
  const register=proto.register,dispatch=pipeline[method],body=pipeline.dispatchToolBody;
  const lookup=pipeline===proto?(runtime,exec)=>runtime.get(exec.name,exec.agent):(runtime,exec)=>runtime.resolveExecution(exec);
  if(typeof register!=='function'||typeof dispatch!=='function'||typeof body!=='function'||
      (pipeline!==proto&&typeof pipeline.resolveExecution!=='function'))throw Error('Unsupported Harness tool dispatch pipeline');
  proto.register=function(definition,...options){
    const callback=this.ctx?.fiber?.runtime?.callback;
    const undo=register.call(this,definition,...options);
    origins.set(definition,{callback,source:callbacks.get(callback)??'plugin:unclassified'});
    return undo;
  };
  pipeline[method]=async function(exec){
    if(!gate?.binding(exec.agent))return dispatch.call(this,exec);
    const definition=lookup(this,exec);
    const identity={definition,name:exec.name,args:JSON.stringify(exec.arguments)};
    try{
      if(!definition||(pipeline!==proto&&definition!==exec.definition))throw Error('Tool definition changed before task approval');
      return await gate.execute(exec,async()=>{
        if(lookup(this,exec)!==definition)throw Error('Tool definition changed during task approval');
        authorized.set(exec,identity);
        try{return await dispatch.call(this,exec);}finally{authorized.delete(exec);}
      }, origins.get(definition)?.source??'plugin:unclassified');
    }catch(error){
      // A denied ACP proxy must also reject the waiting external permission;
      // otherwise the Host would finish its tool while ACP stayed blocked.
      if(origins.get(definition)?.source==='desktop:acp')await acpRejector?.(exec);
      const message=String(error?.message??error);
      return {kind:'post-result',result:{content:[{type:'text',text:message}],isError:true,error:{message}}};
    }
  };
  pipeline.dispatchToolBody=function(exec){
    const identity=authorized.get(exec);
    if(identity&&(identity.definition!==lookup(this,exec)||identity.name!==exec.name||identity.args!==JSON.stringify(exec.arguments)))throw Error('Tool identity or arguments changed after task approval');
    return body.call(this,exec);
  };
}

export function resolveAcpEntry(harnessRoot){
  if(!harnessRoot)return null;
  for(const dir of ['dsh-acp-agents','dsh-acp']){
    const candidate=path.join(harnessRoot,'..',dir,'lib','index.js');
    if(existsSync(candidate))return candidate;
  }
  return null;
}

const root=process.env.DSH_HARNESS_ROOT;
if(root){
  const load=target=>import(pathToFileURL(realpathSync(target)).href);
  const targets=[
    ['packages/fs/tool-fs/lib/index.js','harness:fs'],
    ['packages/fs/tool-fs-search/lib/index.js','harness:fs-search'],
  ];
  const acp=resolveAcpEntry(root);
  const [toolRuntimeMod,acpMod,...knownMods]=await Promise.all([
    load(path.join(root,'packages/core/tools/lib/index.js')),
    acp?load(acp):Promise.resolve(null),
    ...targets.map(([relative])=>load(path.join(root,relative))),
  ]);
  for(let i=0;i<targets.length;i++){
    registerKnownToolCallback(knownMods[i].apply,targets[i][1]);
  }
  if(acpMod)registerKnownToolCallback(acpMod.apply,'desktop:acp');
  const tools=toolRuntimeMod.ToolRuntime.prototype;
  const pipeline=typeof tools.dispatchScheduledExecution==='function'?tools:
    (await load(path.join(root,'packages/core/tools/lib/pipeline.js'))).ToolExecutionPipeline.prototype;
  installRuntimeProvenance(tools,pipeline);
}

export function installDispatchGate(value){gate=value;return()=>{if(gate===value)gate=undefined;};}
const api=Object.freeze({
  binding:agent=>gate?.binding(agent),
  consumeAuthorization(exec){
    if(!exec||!authorized.has(exec)||consumed.has(exec))return false;
    consumed.add(exec);
    return true;
  },
  setAcpRejector(fn){acpRejector=fn;return()=>{if(acpRejector===fn)acpRejector=undefined;};},
});
if(!Object.getOwnPropertyDescriptor(globalThis,Symbol.for('whaleisle.nativeTaskTools'))){
  Object.defineProperty(globalThis,Symbol.for('whaleisle.nativeTaskTools'),{value:api,configurable:false});
}
